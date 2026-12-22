#!/usr/bin/env bash
# Request every enabled domain straight at this server and print one line per domain:
#   <domain> <OK|DOWN|WARN|FAIL> <http code> <note>
#
#   smoke-test.sh [<nginx-dir>] [<ip>]
#     <nginx-dir>  where to read the sites from (default /etc/nginx; the deploy passes the new release)
#     <ip>         where to send the requests (default 127.0.0.1)
#
# HTTPS sites are requested over HTTPS with certificate checks on, so a wrong or missing certificate is a FAIL.
#   OK    nginx routed the domain and something answered (2xx, 3xx, 401, 404 from an app ...)
#   DOWN  502/503/504: nginx is fine, the app is not running on its port
#   WARN  the app returned another 5xx
#   FAIL  no answer, TLS error, or a static site with 403/404 (build missing or unreadable)
# Exit code: 1 if any FAIL. Env: TIMEOUT (seconds per request, default 10), PARALLEL (default 8).
set -uo pipefail
NG="${1:-/etc/nginx}"
IP="${2:-127.0.0.1}"
export TIMEOUT="${TIMEOUT:-10}" IP
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

probe() {
    local d=$1 scheme=$2 kind=$3 port=80 code res note=""
    [[ $scheme == https ]] && port=443
    code="$(curl -sS -o /dev/null --max-time "$TIMEOUT" --resolve "$d:$port:$IP" -w '%{http_code}' "$scheme://$d/" 2>/tmp/smoke-$$-$d.err)" || true
    [[ -z $code ]] && code=000
    if [[ $code == 000 ]]; then
        res=FAIL; note="$(head -c 120 /tmp/smoke-$$-$d.err | tr '\n' ' ')"
    elif [[ $code =~ ^(502|503|504)$ ]]; then
        res=DOWN; note="app not running on its port"
    elif [[ $code == 5* ]]; then
        res=WARN; note="app returned a server error"
    elif [[ $kind == static && $code =~ ^(403|404)$ ]]; then
        res=FAIL; note="static build missing or not readable by www-data"
    else
        res=OK
    fi
    rm -f /tmp/smoke-$$-$d.err
    printf '%s %s %s %s\n' "$d" "$res" "$code" "$note"
}
export -f probe

out="$(python3 "$HERE/sites.py" smoke "$NG" | xargs -r -P "${PARALLEL:-8}" -L 1 bash -c 'probe "$0" "$1" "$2"' | sort)"
echo "$out"
! grep -q '^[^ ]* FAIL ' <<< "$out"
