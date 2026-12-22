#!/usr/bin/env bash
# Installs PostgreSQL. Run as root (carbon install postgres [--pg-version 18]).
# Uses Ubuntu's own package when it has the version, otherwise adds the PostgreSQL apt repo.
# Safe to re-run: an existing cluster and its data are never touched.
# Listens on 127.0.0.1 only (the package default). Admin access: sudo -u postgres psql
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
PG_VERSION=${PG_VERSION:-18}

[ "$(id -u)" = 0 ] || { echo "STOP: run as root"; exit 1; }
[[ $PG_VERSION =~ ^[0-9]+$ ]] || { echo "STOP: PG_VERSION must be a number like 18 (got $PG_VERSION)"; exit 1; }
. /etc/os-release
[ "$ID" = ubuntu ] || { echo "STOP: only Ubuntu is supported (this is $PRETTY_NAME)"; exit 1; }

say() { printf '\n==> %s\n' "$*"; }
# No "| grep -q" here: with pipefail, grep -q closing the pipe early makes the command before it fail.
candidate() {
  local policy
  policy=$(LC_ALL=C apt-cache policy "postgresql-$PG_VERSION" 2>/dev/null) || return 1
  [[ $policy =~ Candidate:\ [0-9] ]]
}

say "packages"
apt-get update -qq
apt-get install -y -qq postgresql-common ca-certificates curl >/dev/null
if ! candidate; then
  echo "Ubuntu has no postgresql-$PG_VERSION: adding the PostgreSQL apt repo (apt.postgresql.org)"
  /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y >/dev/null
  candidate || { echo "STOP: postgresql-$PG_VERSION is not available for $VERSION_CODENAME"; exit 1; }
fi
apt-get install -y -qq "postgresql-$PG_VERSION" >/dev/null

say "service"
systemctl enable --now postgresql
pg_lsclusters

say "listening on"
ss -ltnp 2>/dev/null | grep -E 'postgres' || true
open=$(ss -ltn 2>/dev/null | awk '$4 ~ /:5432$/ && $4 !~ /^(127\.0\.0\.1|\[::1\]):5432$/ {print $4}')
if [ -n "$open" ]; then
  echo "WARNING: PostgreSQL listens on more than localhost. Check listen_addresses in /etc/postgresql/*/main/postgresql.conf"
fi

say "installed"
sudo -u postgres psql -Atc 'select version()'
echo
echo "Next: create one login per app with db-roles (runbook)."
