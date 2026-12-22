#!/usr/bin/env bash
# Installs nginx and certbot from Ubuntu's own packages. Run as root (carbon install nginx).
# Safe to re-run: installed packages are kept, and the nginx config is never touched;
# it comes from the server's nginx repo (devstree-development-001-nginx) via CI/CD.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

[ "$(id -u)" = 0 ] || { echo "STOP: run as root"; exit 1; }
. /etc/os-release
[ "$ID" = ubuntu ] || { echo "STOP: only Ubuntu is supported (this is $PRETTY_NAME)"; exit 1; }

say() { printf '\n==> %s\n' "$*"; }

say "packages"
apt-get update -qq
# python3-certbot-dns-route53: the dev1 wildcard certificate (DNS check through Route 53)
apt-get install -y -qq nginx certbot python3-certbot-dns-route53 >/dev/null

say "Let's Encrypt webroot"
# the nginx repo serves /.well-known/acme-challenge/ from here (snippets/acme-challenge.conf)
install -d -m 755 /var/www/letsencrypt/.well-known/acme-challenge

say "services"
systemctl enable --now nginx
systemctl enable --now certbot.timer 2>/dev/null || echo "certbot.timer not found: check renewals by hand"
if nginx -t 2>/dev/null; then echo "nginx config: ok"; else nginx -t || true; echo "nginx config has errors (shown above): fix them, nginx keeps running the old config"; fi

say "installed"
nginx -v 2>&1
certbot --version
echo
echo "Next: deploy the server's nginx repo (its README, 'Adopting the server')."
