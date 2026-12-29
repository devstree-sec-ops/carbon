#!/usr/bin/env bash
# Installs Docker with compose from Ubuntu's packages, and lets the user who ran sudo use it
# without sudo (group docker). Run with sudo (carbon install docker).
# Being in that group is as good as being root: only add users who may have full access.
# Safe to re-run: a Docker that is already installed is kept, whichever way it was installed.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

[ "$(id -u)" = 0 ] || { echo "STOP: run with sudo"; exit 1; }
. /etc/os-release
[ "$ID" = ubuntu ] || { echo "STOP: only Ubuntu is supported (this is $PRETTY_NAME)"; exit 1; }
APP_USER=${SUDO_USER:-}
if [ -z "$APP_USER" ] || [ "$APP_USER" = root ]; then
  echo "STOP: log in as the user that runs the apps (ubuntu) and use sudo: that user gets access to Docker"; exit 1
fi

say() { printf '\n==> %s\n' "$*"; }

say "packages"
if command -v docker >/dev/null; then
  echo "Docker already installed"
  docker compose version >/dev/null 2>&1 || { echo "STOP: this Docker has no compose plugin. Install it from the same source as Docker."; exit 1; }
else
  apt-get update -qq
  apt-get install -y -qq docker.io docker-compose-v2 docker-buildx >/dev/null
fi
systemctl enable --now docker

say "access for $APP_USER"
if [[ " $(id -nG "$APP_USER") " == *" docker "* ]]; then
  echo "already in the docker group"
else
  usermod -aG docker "$APP_USER"
  echo "added to the docker group. LOG OUT AND BACK IN before using docker or carbon start."
fi

say "installed"
docker --version
docker compose version
