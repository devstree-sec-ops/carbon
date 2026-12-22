#!/usr/bin/env bash
# Warn about domains this change enables whose DNS does not point to the server yet.
# The deploy cannot get their certificates and leaves them off, so this tells the author before merging.
#   bash ci/dns-check.sh <base-ref>        e.g. origin/main
# Always exits 0: DNS may be set up between the review and the merge. The IP is [server] public_ip in carbon.toml.
set -uo pipefail
BASE="${1:?usage: ci/dns-check.sh <base-ref>}"
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IP="$(python3 -c 'import sys,tomllib; print(tomllib.load(open(sys.argv[1],"rb"))["server"].get("public_ip",""))' "$REPO/carbon.toml")"
[[ -n $IP ]] || { echo "no [server] public_ip in carbon.toml: DNS not checked"; exit 0; }
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
git -C "$REPO" archive "$BASE" nginx | tar -x -C "$TMP" 2>/dev/null || mkdir -p "$TMP/nginx/sites-enabled"
names() { python3 "$REPO/deploy/sites.py" smoke "$1" | cut -d' ' -f1 | sort -u; }
new="$(comm -13 <(names "$TMP/nginx") <(names "$REPO/nginx"))"
[[ -n $new ]] || { echo "no new domains"; exit 0; }
for d in $new; do
    got="$(dig +short A "$d" @8.8.8.8 | grep -E '^[0-9.]+$' | sort -u | tr '\n' ' ')"
    if [[ "${got% }" == "$IP" ]]; then
        echo "OK    $d -> $IP"
    else
        msg="$d resolves to [${got% }], not $IP. Create the A record before merging, or the deploy leaves this site off."
        [[ ${GITHUB_ACTIONS:-} == true ]] && echo "::warning::$msg" || echo "WARN  $msg"
    fi
done
exit 0
