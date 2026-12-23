#!/usr/bin/env bash
# Installs carbon on Linux and macOS from its GitHub release (Windows: get.ps1).
#   curl -fsSL https://raw.githubusercontent.com/tejus-devstree/carbon/HEAD/get.sh | bash
# With sudo bash it goes to /usr/local/bin, else to ~/.local/bin.
# CARBON_VERSION=v0.1.0 picks a version (default: latest). CARBON_DIR picks the folder.
set -euo pipefail
VERSION=${CARBON_VERSION:-latest}
case "$(uname -s)" in Linux) OS=linux ;; Darwin) OS=darwin ;; *) echo "unsupported system $(uname -s) (Windows: use get.ps1)"; exit 1 ;; esac
case "$(uname -m)" in x86_64) ARCH=amd64 ;; aarch64|arm64) ARCH=arm64 ;; *) echo "unsupported CPU $(uname -m)"; exit 1 ;; esac
if [ -n "${CARBON_DIR:-}" ]; then DIR=$CARBON_DIR
elif [ "$(id -u)" = 0 ]; then DIR=/usr/local/bin
else DIR=$HOME/.local/bin; fi

base=https://github.com/tejus-devstree/carbon/releases
if [ "$VERSION" = latest ]; then
  # GitHub redirects this page to .../tag/<version>. Its latest/download links can lag behind a new release.
  page=$(curl -fsSIL -o /dev/null -w '%{url_effective}' "$base/latest") || { echo "could not reach GitHub"; exit 1; }
  VERSION=${page##*/}
fi
from=$base/download/$VERSION
name=carbon-$OS-$ARCH
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
for f in "$name" SHA256SUMS; do
  curl -fsSL -o "$tmp/$f" "$from/$f" || { echo "could not download $f of release $VERSION"; exit 1; }
done
if command -v sha256sum >/dev/null; then have=$(sha256sum "$tmp/$name"); else have=$(shasum -a 256 "$tmp/$name"); fi
want=$(awk -v n="$name" '$2 == n { print $1 }' "$tmp/SHA256SUMS")
[ -n "$want" ] && [ "$want" = "${have%% *}" ] || { echo "checksum mismatch: not installed"; exit 1; }
mkdir -p "$DIR"
install -m 755 "$tmp/$name" "$DIR/carbon"
echo "installed $("$DIR/carbon" --version) to $DIR/carbon"
case ":$PATH:" in *":$DIR:"*) ;; *) echo "add $DIR to PATH:  export PATH=\"$DIR:\$PATH\"" ;; esac
