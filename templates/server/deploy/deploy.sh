#!/usr/bin/env bash
# Apply this repo's nginx/ folder to /etc/nginx. Run by CodeDeploy (AfterInstall, as root) on every merge to main.
# It can also be run by hand from an unpacked bundle:  sudo bash deploy/deploy.sh
#
# Owns these paths in /etc/nginx (everything else, such as mime.types and modules, is left alone):
#   nginx.conf  conf.d/  snippets/  sites-available/  sites-enabled/
#
# Steps, under a lock shared with the certificate renewal hook:
#   1. run the repo checks on the bundle (ci/lint.py), so a merge that skipped CI still cannot go live
#   2. stop if the live files differ from the last deployed release (a hand edit on the server)
#   3. find missing Let's Encrypt certificates. New sites without one are held back for step 7. If a site that is
#      live now needs one, issue it first; on failure stop, nothing changed
#   4. save /etc/nginx to a backup, smoke test the current sites
#   5. copy the release in, rebuild the sites-enabled links, nginx -t, reload
#   6. smoke test again; a site that answered before and fails now -> restore the backup and reload
#   7. issue the certificates of the sites held back and turn each one on. A site whose DNS is not ready stays off,
#      the others go live, and the deploy ends as failed so it is noticed. Re-run it once DNS is ready.
#   8. record the release, report certificates no site uses any more
# On any failure in steps 5 and 6 the backup is restored, so the running config is always one that passed.
#
# First deploy on a server on a server that already has sites (a fresh Ubuntu nginx needs nothing):
#   sudo touch /etc/nginx/.adopt-ok      then run the deploy. Old folders are moved to /var/lib/nginx-deploy/pre-cicd-*.
# A hand edit blocks deploys. Move the change into git, or discard it once with:
#   sudo touch /etc/nginx/.discard-hand-edits      then re-run the deploy.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BUNDLE="$(dirname "$HERE")"
# Paths can be moved for a test run (DEPLOY_TEST=1 also skips the root-only parts).
NGX="${NGINX_DIR:-/etc/nginx}"
STATE="${DEPLOY_STATE:-/var/lib/nginx-deploy}"
BIN="${DEPLOY_BIN:-/opt/nginx-deploy/bin}"
LOCK="${DEPLOY_LOCK:-/run/nginx-deploy.lock}"
ACME_ROOT="${ACME_ROOT:-/var/www/letsencrypt}"
LIVE_DIR="${LE_LIVE:-/etc/letsencrypt/live}"
TEST="${DEPLOY_TEST:-}"
ID="${DEPLOYMENT_ID:-manual-$(date +%Y%m%d-%H%M%S)}"
MANAGED_DIRS=(conf.d snippets sites-available sites-enabled)
OLD_LAYOUT=(base base.copy-backup projects projects.failed projects.manual-backup nginx.conf.orig)
HOOK="${RENEW_HOOK:-/etc/letsencrypt/renewal-hooks/deploy/reload-nginx.sh}"
KEEP=10

log()  { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*"; }
die()  { printf '[%s] ERROR: %s\n' "$(date +%H:%M:%S)" "$*" >&2; exit 1; }

[[ $EUID -eq 0 || -n $TEST ]] || die "run as root"
for c in nginx rsync python3 flock curl tar diff; do command -v $c >/dev/null || die "$c is not installed"; done
EMAIL="$(python3 -c 'import sys,tomllib; print(tomllib.load(open(sys.argv[1],"rb"))["server"].get("email",""))' "$BUNDLE/carbon.toml")"
[[ $EMAIL == *@* ]] || die "set [server] email in carbon.toml (Let's Encrypt needs it)"
[[ -f $BUNDLE/nginx/nginx.conf ]] || die "no nginx/nginx.conf in $BUNDLE"
mkdir -p "$STATE/releases" "$STATE/backups" "$ACME_ROOT"

exec 9>"$LOCK"
flock -w 900 9 || die "another nginx deploy or certificate renewal is still running"
log "deploy $ID from $BUNDLE"

# ---------------------------------------------------------------- 1. checks on the bundle
python3 "$BUNDLE/ci/lint.py" || die "repo checks failed: nothing changed"

# ---------------------------------------------------------------- 2. hand edits
ADOPT=0
if [[ ! -e $STATE/current ]]; then
    # a fresh Ubuntu nginx (only the default site) is taken over right away; anything else needs a person's OK
    fresh=1
    for p in "${OLD_LAYOUT[@]}"; do [[ ! -e $NGX/$p && ! -L $NGX/$p ]] || fresh=0; done
    [[ ! -L $NGX/nginx.conf ]] || fresh=0
    [[ -z $(find "$NGX/conf.d" "$NGX/sites-enabled" -mindepth 1 ! -name default 2>/dev/null) ]] || fresh=0
    [[ $fresh -eq 1 || -e $NGX/.adopt-ok ]] || die "first deploy on this server: read the README (Adopting a server), then: sudo touch $NGX/.adopt-ok"
    ADOPT=1
    log "first deploy: taking over /etc/nginx"
else
    drift=""
    for d in "${MANAGED_DIRS[@]}"; do
        drift+="$(diff -r --no-dereference "$STATE/current/nginx/$d" "$NGX/$d" 2>&1 || true)"
    done
    drift+="$(diff --no-dereference "$STATE/current/nginx/nginx.conf" "$NGX/nginx.conf" 2>&1 || true)"
    if [[ -n $drift ]]; then
        if [[ -e $NGX/.discard-hand-edits ]]; then
            log "discarding hand edits on the server (.discard-hand-edits):"; echo "$drift" | head -40
        else
            echo "$drift" | head -60 >&2
            die "files in /etc/nginx were edited by hand since the last deploy (above). Move the change into git, or discard it: sudo touch $NGX/.discard-hand-edits, then re-run. Nothing changed."
        fi
    fi
fi

# ---------------------------------------------------------------- stage the release: real links in sites-enabled
STAGE="$STATE/staging-$ID"
rm -rf "$STAGE"; mkdir -p "$STAGE"
cp -a "$BUNDLE/nginx/." "$STAGE/"
mkdir -p "${MANAGED_DIRS[@]/#/$STAGE/}"   # git keeps no empty folders
for e in "$STAGE"/sites-enabled/*; do
    [[ -e $e || -L $e ]] || continue
    if [[ -L $e ]]; then t="$(readlink "$e")"; else t="$(head -c 512 "$e")"; fi   # a link checked out as a text file
    [[ $t == ../sites-available/*.conf && -f $STAGE/sites-enabled/$t ]] || die "$(basename "$e"): not a link into sites-available"
    rm -f "$e"; ln -s "$t" "$e"
done
cleanup_stage() { rm -rf "$STAGE"; }
trap cleanup_stage EXIT

# ---------------------------------------------------------------- 3. certificates
# Certificates are issued through the running nginx: the default server (conf.d/99-default-server.conf) answers the
# Let's Encrypt check for any name. A new server has it only after step 5, so new sites get theirs in step 7.
has_cert() { [[ -e $LIVE_DIR/$1/fullchain.pem ]]; }
issue() { EMAIL="$EMAIL" bash "$HERE/issue-certs.sh" "$@"; }
now=() held=()
while read -r cert entry; do
    [[ -n $cert ]] || continue
    has_cert "$cert" && continue
    if [[ -L $NGX/sites-enabled/$entry && $ADOPT -eq 0 ]]; then now+=("$cert"); else held+=("$entry"); fi
done < <(python3 "$HERE/sites.py" cert-sites "$STAGE")
if [[ ${#now[@]} -gt 0 ]]; then
    log "issuing certificates for live sites: ${now[*]}"
    issue "${now[@]}" || die "a site that is live now needs a certificate that could not be issued (usually DNS). Nothing changed."
fi
declare -A wanted=() target=()   # entry -> its certificates, its file
if [[ ${#held[@]} -gt 0 ]]; then
    mapfile -t held < <(printf '%s\n' "${held[@]}" | sort -u)
    while read -r cert entry; do wanted[$entry]+="$cert "; done < <(python3 "$HERE/sites.py" cert-sites "$STAGE")
    for e in "${held[@]}"; do target[$e]="$(readlink "$STAGE/sites-enabled/$e")"; rm -f "$STAGE/sites-enabled/$e"; done
    log "new sites waiting for a certificate: ${held[*]}"
fi

# ---------------------------------------------------------------- 4. backup + smoke test before
BACKUP="$STATE/backups/before-$ID.tgz"
tar czf "$BACKUP" -C "$(dirname "$NGX")" "$(basename "$NGX")"
log "backup: $BACKUP"
bash "$HERE/smoke-test.sh" "$STAGE" > "$STATE/smoke-before.txt" || true

restore() {
    log "RESTORING the previous config: $1"
    rm -rf "$NGX.failed"
    mv "$NGX" "$NGX.failed"
    tar xzf "$BACKUP" -C "$(dirname "$NGX")"
    if nginx -t 2>/dev/null; then systemctl reload nginx; log "previous config restored and reloaded (failed copy: $NGX.failed)"
    else log "WARNING: the restored config does not pass nginx -t either; nginx was not reloaded"; fi
    die "$1"
}

# ---------------------------------------------------------------- 5. apply
if [[ $ADOPT -eq 1 ]]; then
    OLD="$STATE/pre-cicd-$(date +%Y%m%d-%H%M%S)"; mkdir -p "$OLD"
    for p in "${OLD_LAYOUT[@]}"; do [[ -e $NGX/$p || -L $NGX/$p ]] && mv "$NGX/$p" "$OLD/"; done
    for d in "${MANAGED_DIRS[@]}"; do [[ -d $NGX/$d ]] && mv "$NGX/$d" "$OLD/$d"; done   # Ubuntu defaults, never loaded before
    log "old layout moved to $OLD"
fi
rm -f "$NGX/nginx.conf"
install -m 644 "$STAGE/nginx.conf" "$NGX/nginx.conf"
owner=(--chown=root:root); [[ -n $TEST ]] && owner=(--no-owner --no-group)
for d in "${MANAGED_DIRS[@]}"; do
    mkdir -p "$NGX/$d"
    rsync -a --delete "${owner[@]}" --chmod=D755,F644 "$STAGE/$d/" "$NGX/$d/"
done

nginx -t 2>&1 | sed 's/^/    /' || true
nginx -t 2>/dev/null || restore "nginx -t failed on the new config"
systemctl reload nginx
log "nginx reloaded"
sleep "${RELOAD_WAIT:-2}"

# ---------------------------------------------------------------- 6. smoke test after
bash "$HERE/smoke-test.sh" "$NGX" > "$STATE/smoke-after.txt" || true
regressions="$(awk 'NR==FNR { before[$1]=$2; next } ($2=="FAIL" || $2=="DOWN") && (before[$1]=="OK" || before[$1]=="WARN" || ($2=="FAIL" && before[$1]=="DOWN")) { print "    " $0 "   (before: " before[$1] ")" }' \
    "$STATE/smoke-before.txt" "$STATE/smoke-after.txt")"
sed 's/^/    /' "$STATE/smoke-after.txt"
[[ -z $regressions ]] || { echo "$regressions" >&2; restore "sites that answered before fail now (above)"; }
grep -q ' FAIL ' "$STATE/smoke-after.txt" && log "some sites FAIL, but they failed before this deploy too"

# ---------------------------------------------------------------- 7. new sites: certificate, then on
off=()
if [[ ${#held[@]} -gt 0 ]]; then
    need=()
    for e in "${held[@]}"; do for c in ${wanted[$e]}; do has_cert "$c" || need+=("$c"); done; done
    mapfile -t need < <(printf '%s\n' "${need[@]}" | sort -u)
    issue "${need[@]}" || true   # one bad domain does not stop the others; checked per site below
    for e in "${held[@]}"; do
        why=""
        for c in ${wanted[$e]}; do has_cert "$c" || why="no certificate for $c (see above, usually DNS)"; done
        if [[ -z $why ]]; then
            ln -s "${target[$e]}" "$NGX/sites-enabled/$e"
            if nginx -t 2>/dev/null; then log "on: $e"; continue; fi
            nginx -t 2>&1 | sed 's/^/    /' || true
            rm -f "$NGX/sites-enabled/$e"; why="nginx -t fails with it"
        fi
        log "STAYS OFF: $e: $why"; off+=("$e")
    done
    systemctl reload nginx
    sleep "${RELOAD_WAIT:-2}"
    bash "$HERE/smoke-test.sh" "$NGX" > "$STATE/smoke-after.txt" || true
    for e in "${held[@]}"; do grep "^${e%.conf} " "$STATE/smoke-after.txt" | sed 's/^/    new: /' || true; done
fi

# ---------------------------------------------------------------- 8. record, tools, report
REL="$STATE/releases/$ID"
rm -rf "$REL"; mkdir -p "$REL/nginx"
cp -a "$NGX/nginx.conf" "${MANAGED_DIRS[@]/#/$NGX/}" "$REL/nginx/"
ln -sfn "$REL" "$STATE/current"
rm -f "$NGX/.adopt-ok" "$NGX/.discard-hand-edits"
ls -1dt "$STATE"/releases/*/ | tail -n +$((KEEP + 1)) | xargs -r rm -rf
ls -1t "$STATE"/backups/*.tgz | tail -n +$((KEEP + 1)) | xargs -r rm -f

mkdir -p "$BIN" "$(dirname "$HOOK")"
rsync -a --delete --chmod=D755,F755 "$HERE/" "$BIN/"
printf '#!/bin/sh\n# installed by nginx deploy: reload nginx after a renewal, never during a deploy\nexec flock -w 900 /run/nginx-deploy.lock sh -c "nginx -t -q && systemctl reload nginx"\n' > "$HOOK"
chmod 755 "$HOOK"

if command -v certbot >/dev/null; then
    used="$(python3 "$HERE/sites.py" certs "$NGX")"
    unused="$(certbot certificates 2>/dev/null | awk '/Certificate Name:/ {print $3}' | grep -vxF -f <(echo "$used") || true)"
    [[ -z $unused ]] || log "certificates no enabled site uses (delete with: sudo certbot delete --cert-name <name>): $(echo $unused)"
fi
[[ ${#off[@]} -eq 0 ]] || die "everything else is live, but these new sites are still off: ${off[*]}. Fix the reason above and re-run the deploy."
log "deploy $ID done"
