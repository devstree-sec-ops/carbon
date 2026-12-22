#!/usr/bin/env bash
# Installs git (carbon clone needs it). Run as root (carbon install git).
# Works on Ubuntu/Debian (apt) and Amazon Linux/Fedora (dnf). Safe to re-run.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

[ "$(id -u)" = 0 ] || { echo "STOP: run as root"; exit 1; }

if command -v git >/dev/null; then
  echo "already installed: $(git --version)"
  exit 0
fi
if command -v apt-get >/dev/null; then
  apt-get update -qq
  apt-get install -y -qq git ca-certificates >/dev/null
elif command -v dnf >/dev/null; then
  dnf install -y -q git
else
  echo "STOP: neither apt-get nor dnf found: install git by hand"; exit 1
fi
echo "installed: $(git --version)"
