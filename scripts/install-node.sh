#!/usr/bin/env bash
# Installs nvm, Node.js, PM2 and pnpm for the user who ran sudo. Run with sudo (carbon install node).
# Same steps as https://nodejs.org/en/download (Linux, nvm), always with the latest nvm release.
# CARBON_NODE_VERSION (not NODE_VERSION, which nvm's own installer reads): previous-lts (default), lts, or a version like 24 or 24.1.0
# Safe to re-run: a Node.js of the same major version is kept, not upgraded under running apps.
set -euo pipefail
WANT=${CARBON_NODE_VERSION:-previous-lts}
unset NODE_VERSION
LINK_DIR=${LINK_DIR:-/usr/local/bin}

[ "$(id -u)" = 0 ] || { echo "STOP: run with sudo"; exit 1; }
APP_USER=${SUDO_USER:-}
if [ -z "$APP_USER" ] || [ "$APP_USER" = root ]; then
  echo "STOP: log in as the user that runs the apps (ubuntu) and use sudo: nvm and PM2 belong to that user"; exit 1
fi
APP_HOME=$(getent passwd "$APP_USER" | cut -d: -f6)
[ -d "$APP_HOME" ] || { echo "STOP: $APP_USER has no home folder"; exit 1; }
case $WANT in
  previous-lts) spec='lts/-1' ;;
  lts) spec='lts/*' ;;
  *) [[ $WANT =~ ^[0-9]+(\.[0-9]+){0,2}$ ]] || { echo "STOP: the version must be previous-lts, lts or a version like 24"; exit 1; }
     spec=$WANT ;;
esac
LINKS="node npm npx pm2 pnpm"
# never replace a command that was installed another way
for c in $LINKS; do
  f=$LINK_DIR/$c
  if [ -e "$f" ] || [ -L "$f" ]; then
    [[ $(readlink "$f" || true) == "$APP_HOME"/.nvm/* ]] || { echo "STOP: $f exists and is not from nvm. Nothing was changed."; exit 1; }
  fi
done

say() { printf '\n==> %s\n' "$*"; }
as_user() { runuser -u "$APP_USER" -- env HOME="$APP_HOME" USER="$APP_USER" NVM_DIR="$APP_HOME/.nvm" "$@"; }

say "nvm"
# github.com answers .../releases/latest with a redirect to .../releases/tag/<version>
latest=$(curl -fsS -o /dev/null -w '%{redirect_url}' https://github.com/nvm-sh/nvm/releases/latest)
nvm_tag=${latest##*/}
[[ $nvm_tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "STOP: could not find the latest nvm release (got '$latest')"; exit 1; }
if [ -s "$APP_HOME/.nvm/nvm.sh" ]; then
  echo "already installed"
else
  # shellcheck disable=SC2016
  as_user bash -c 'set -e; cd; [ -f .bashrc ] || touch .bashrc; t=$(mktemp); trap "rm -f $t" EXIT
    curl -fsSL "https://raw.githubusercontent.com/nvm-sh/nvm/$1/install.sh" -o "$t"; PROFILE=$HOME/.bashrc bash "$t" >"$t.log" 2>&1 || { cat "$t.log"; rm -f "$t.log"; exit 1; }; rm -f "$t.log"' _ "$nvm_tag"
  echo "installed $nvm_tag"
fi

say "Node.js ($WANT), PM2 and pnpm"
# nvm does not work under "set -eu", so every step is checked by hand
# shellcheck disable=SC2016
as_user bash -c 'cd; . "$NVM_DIR/nvm.sh" --no-use || exit 1
  want=$(nvm version-remote "$1"); [[ $want == v* ]] || { echo "STOP: there is no Node.js $1"; exit 1; }
  look=$want; [[ $1 == *.* ]] || { look=${want#v}; look=${look%%.*}; }
  have=$(nvm version "$look")
  if [[ $have == v* ]]; then echo "Node.js $have already installed"
  else nvm install "$want" >/dev/null 2>&1 || { echo "STOP: installing Node.js $want failed"; exit 1; }; have=$want; echo "installed Node.js $have"; fi
  nvm alias default "$have" >/dev/null && nvm use "$have" >/dev/null || exit 1
  # pnpm itself, not corepack: it switches to each repo packageManager version on its own
  for tool in pm2 pnpm; do
    if [ -x "$NVM_BIN/$tool" ]; then echo "$tool already installed"
    else npm install -g --no-fund --no-audit --no-update-notifier --loglevel=error "$tool" >/dev/null || { echo "STOP: installing $tool failed"; exit 1; }; echo "installed $tool"; fi
  done' _ "$spec"
# shellcheck disable=SC2016
bin=$(as_user bash -c '. "$NVM_DIR/nvm.sh" --no-use; dirname "$(nvm which default)"')
for c in $LINKS; do [ -x "$bin/$c" ] || { echo "STOP: $c is missing in $bin"; exit 1; }; done

say "commands for everyone"
# nvm only loads in interactive shells; deploy hooks, cron and sudo need these links
for c in $LINKS; do ln -sfn "$bin/$c" "$LINK_DIR/$c"; done
echo "$LINKS: linked in $LINK_DIR to $bin"

say "PM2 starts on boot"
env HOME=/root PATH="$bin:$PATH" "$bin/pm2" startup systemd -u "$APP_USER" --hp "$APP_HOME" >/dev/null
systemctl is-enabled "pm2-$APP_USER"

say "installed"
version() { as_user env PATH="$bin:$PATH" "$bin/$1" --version | tail -1; }
echo "node $(version node)  npm $(version npm)  pm2 $(version pm2)  pnpm $(version pnpm)"
echo
echo "Next: after starting apps with pm2, run 'pm2 save' so they come back after a reboot."
