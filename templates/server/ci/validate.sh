#!/usr/bin/env bash
# Real `nginx -t` on the repo's config, in Docker, with the server's layout:
#   bash ci/validate.sh
# The repo's nginx/ is copied over the image's /etc/nginx (the image keeps its own mime.types).
# Upstreams are not running, so only the config itself is tested. Let's Encrypt certificates exist only on the
# server: a throwaway self-signed certificate is placed at every path the config names.
# NGINX_IMAGE: keep it on the server's nginx version (nginx -v on the server).
set -euo pipefail
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IMAGE="${NGINX_IMAGE:-nginx:1.30-alpine}"

docker run --rm -v "$REPO/nginx:/repo-nginx:ro" "$IMAGE" sh -ec '
    rm -rf /etc/nginx/conf.d
    cp -a /repo-nginx/. /etc/nginx/
    # a sites-enabled link checked out as a plain text file holds its target as text
    for e in /etc/nginx/sites-enabled/*; do
        [ -e "$e" ] || [ -L "$e" ] || continue
        [ -L "$e" ] || { t=$(cat "$e"); rm "$e"; ln -s "$t" "$e"; }
    done
    id www-data >/dev/null 2>&1 || adduser -D -H -G www-data www-data
    mkdir -p /etc/nginx/modules-enabled /var/www/letsencrypt
    paths=$(cat /etc/nginx/snippets/*.conf /etc/nginx/conf.d/*.conf /etc/nginx/sites-enabled/*.conf 2>/dev/null \
        | sed -nE "s/^[[:space:]]*ssl_certificate(_key)?[[:space:]]+([^;]*);.*/\2/p" | sort -u)
    if [ -n "$paths" ]; then
        command -v openssl >/dev/null || apk add -q --no-cache openssl >/dev/null
        openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=validate -keyout /tmp/key.pem -out /tmp/cert.pem 2>/dev/null
        for p in $paths; do
            mkdir -p "$(dirname "$p")"
            case "$p" in *privkey*|*.key) cp /tmp/key.pem "$p" ;; *) cp /tmp/cert.pem "$p" ;; esac
        done
    fi
    nginx -t'
