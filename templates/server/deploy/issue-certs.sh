#!/usr/bin/env bash
# Issue Let's Encrypt certificates on this server for domains whose DNS already points here.
# Uses `certbot certonly --webroot`: it only writes certificates to /etc/letsencrypt/live/<domain>/
# and never edits the nginx confs (those stay in git).
#
#   sudo EMAIL=you@devstree.in /opt/nginx-deploy/bin/issue-certs.sh <domain> [<domain> ...]
#   sudo EMAIL=... /opt/nginx-deploy/bin/issue-certs.sh --dry-run <domain>   # full test against LE staging, saves nothing
#
# For each domain, in order:
#   1. skip it if a certificate already exists (use --force to renew it now)
#   2. check public DNS resolves to this server's public IP
#   3. check nginx serves the ACME challenge path for it (locally, then via the public IP)
#   4. run certbot
# Once only: installs a renewal hook that reloads nginx after every automatic renewal.
#
# Prerequisites: nginx running with the config from this repo, and port 80 open to 0.0.0.0/0 in the
# security group (Let's Encrypt validates from many locations).
set -uo pipefail

WEBROOT=/var/www/letsencrypt
HOOK=/etc/letsencrypt/renewal-hooks/deploy/reload-nginx.sh
STAGING=0
FORCE=0
DOMAINS=()

for arg in "$@"; do
    case "$arg" in
        --dry-run) STAGING=1 ;;
        --force)   FORCE=1 ;;
        -h|--help) sed -n '2,19p' "$0"; exit 0 ;;
        -*)        echo "unknown option: $arg" >&2; exit 2 ;;
        *)         DOMAINS+=("$arg") ;;
    esac
done

if [[ -t 1 ]]; then G=$'\e[32m' Y=$'\e[33m' R=$'\e[31m' B=$'\e[1m' N=$'\e[0m'; else G= Y= R= B= N=; fi
die() { printf '%sERROR:%s %s\n' "$R" "$N" "$*" >&2; exit 1; }

[[ $EUID -eq 0 ]] || die "run as root (sudo)"
[[ ${#DOMAINS[@]} -gt 0 ]] || { sed -n '2,19p' "$0"; exit 2; }
[[ -n "${EMAIL:-}" ]] || die "set EMAIL=<address> (Let's Encrypt sends expiry warnings there)"
for d in "${DOMAINS[@]}"; do
    [[ "$d" =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$ ]] || die "not a domain name: $d"
done
systemctl is-active --quiet nginx || die "nginx is not running"

if ! command -v certbot >/dev/null; then
    echo "installing certbot..."
    apt-get install -y -q certbot >/dev/null || die "could not install certbot"
fi
command -v dig >/dev/null || apt-get install -y -q dnsutils >/dev/null

# This server's public IP (EC2 metadata IMDSv2, else an external echo service).
TOKEN="$(curl -s -m 2 -X PUT http://169.254.169.254/latest/api/token -H 'X-aws-ec2-metadata-token-ttl-seconds: 60' || true)"
MYIP="$(curl -s -m 2 -H "X-aws-ec2-metadata-token: $TOKEN" http://169.254.169.254/latest/meta-data/public-ipv4 || true)"
[[ "$MYIP" =~ ^[0-9.]+$ ]] || MYIP="$(curl -s -m 5 https://checkip.amazonaws.com | tr -d '[:space:]')"
[[ "$MYIP" =~ ^[0-9.]+$ ]] || die "could not determine this server's public IP"
printf '%sServer public IP: %s%s%s\n\n' "$B" "$MYIP" "$([[ $STAGING -eq 1 ]] && echo '   (DRY RUN: nothing is saved)')" "$N"

mkdir -p "$WEBROOT/.well-known/acme-challenge"

# challenge_ok <domain> <ip> : write a token into the webroot and fetch it through nginx at <ip>
challenge_ok() {
    local tok body
    tok="precheck-$RANDOM$RANDOM"
    echo "$tok" > "$WEBROOT/.well-known/acme-challenge/$tok"
    body="$(curl -s -m 10 --resolve "$1:80:$2" "http://$1/.well-known/acme-challenge/$tok" || true)"
    rm -f "$WEBROOT/.well-known/acme-challenge/$tok"
    [[ "$body" == "$tok" ]]
}

issued=() skipped=() failed=()
for d in "${DOMAINS[@]}"; do
    printf '%s== %s%s\n' "$B" "$d" "$N"

    if [[ -e "/etc/letsencrypt/live/$d/fullchain.pem" && $FORCE -eq 0 && $STAGING -eq 0 ]]; then
        exp="$(openssl x509 -enddate -noout -in "/etc/letsencrypt/live/$d/fullchain.pem" | cut -d= -f2)"
        printf '   %sSKIP%s  certificate already exists (expires %s). Use --force to renew now\n' "$Y" "$N" "$exp"
        skipped+=("$d"); continue
    fi

    ips="$(dig +short A "$d" @8.8.8.8 | grep -E '^[0-9.]+$' | sort -u | tr '\n' ' ')"
    if [[ "${ips% }" != "$MYIP" ]]; then
        printf '   %sFAIL%s  DNS: %s resolves to [%s], expected %s (record not changed or not propagated yet)\n' \
            "$R" "$N" "$d" "${ips% }" "$MYIP"
        failed+=("$d"); continue
    fi
    echo "   DNS ok ($MYIP)"

    if ! challenge_ok "$d" 127.0.0.1; then
        printf '   %sFAIL%s  nginx does not serve /.well-known/acme-challenge/ for %s (is the config from this repo deployed?)\n' "$R" "$N" "$d"
        failed+=("$d"); continue
    fi
    if ! challenge_ok "$d" "$MYIP"; then
        printf '   %sFAIL%s  challenge path not reachable via %s:80 (open port 80 to 0.0.0.0/0 in the security group)\n' "$R" "$N" "$MYIP"
        failed+=("$d"); continue
    fi
    echo "   challenge path ok"

    args=(certonly --webroot -w "$WEBROOT" -d "$d" --agree-tos -m "$EMAIL" --non-interactive --no-eff-email)
    [[ $STAGING -eq 1 ]] && args+=(--dry-run)
    [[ $FORCE -eq 1 ]] && args+=(--force-renewal)
    if certbot "${args[@]}" >/tmp/certbot-"$d".log 2>&1; then
        if [[ $STAGING -eq 1 ]]; then printf '   %sOK%s    dry run passed (nothing saved)\n' "$G" "$N"
        else printf '   %sOK%s    /etc/letsencrypt/live/%s/fullchain.pem\n' "$G" "$N" "$d"; fi
        issued+=("$d")
    else
        printf '   %sFAIL%s  certbot failed:\n' "$R" "$N"
        sed 's/^/          /' /tmp/certbot-"$d".log | tail -15
        failed+=("$d")
    fi
done

# Reload nginx after every automatic renewal (certbot's systemd timer renews ~30 days before expiry).
if [[ ! -x "$HOOK" ]]; then
    mkdir -p "$(dirname "$HOOK")"
    printf '#!/bin/sh\n# installed by issue-certs.sh: reload nginx after a renewal, never during a deploy\nexec flock -w 900 /run/nginx-deploy.lock sh -c "nginx -t -q && systemctl reload nginx"\n' > "$HOOK"
    chmod +x "$HOOK"
    echo
    echo "Installed renewal hook: $HOOK"
fi

printf '\n%sSummary:%s %s%d issued%s, %s%d skipped%s, %s%d failed%s\n' "$B" "$N" \
    "$G" "${#issued[@]}" "$N" "$Y" "${#skipped[@]}" "$N" "$R" "${#failed[@]}" "$N"
[[ ${#issued[@]} -gt 0 ]] && printf '  issued:  %s\n' "${issued[*]}"
[[ ${#failed[@]} -gt 0 ]] && printf '  failed:  %s\n' "${failed[*]}"
if [[ ${#issued[@]} -gt 0 && $STAGING -eq 0 ]]; then
    echo
    echo "Certificates are ready. A deploy that references them can now go live."
    echo "Auto-renewal check: sudo certbot renew --dry-run"
fi
[[ ${#failed[@]} -eq 0 ]]
