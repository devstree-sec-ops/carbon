#!/usr/bin/env bash
# Installs the carbon binary from the GitHub release.
#   curl -fsSL https://raw.githubusercontent.com/tejus-devstree/carbon/main/get.sh | bash
# Private repo: export GITHUB_TOKEN=<token with read access> first.
# CARBON_VERSION=v0.1.0 picks a version (default: latest). CARBON_DIR picks the folder
# (default: /usr/local/bin as root or with sudo, else ~/.local/bin).
set -euo pipefail
REPO=${CARBON_REPO:-tejus-devstree/carbon}
VERSION=${CARBON_VERSION:-latest}
case "$(uname -m)" in x86_64) ARCH=amd64 ;; aarch64|arm64) ARCH=arm64 ;; *) echo "unsupported CPU $(uname -m)"; exit 1 ;; esac
if [ -n "${CARBON_DIR:-}" ]; then DIR=$CARBON_DIR
elif [ "$(id -u)" = 0 ]; then DIR=/usr/local/bin
else DIR=$HOME/.local/bin; fi

api=https://api.github.com/repos/$REPO/releases/$([ "$VERSION" = latest ] && echo latest || echo "tags/$VERSION")
auth=(); [ -n "${GITHUB_TOKEN:-}" ] && auth=(-H "Authorization: Bearer $GITHUB_TOKEN")
json=$(curl -fsSL "${auth[@]}" "$api") || { echo "release $VERSION of $REPO not found (private repo: set GITHUB_TOKEN)"; exit 1; }
asset_url() { python3 -c 'import json,sys; r=json.load(sys.stdin); print(next(a["url"] for a in r["assets"] if a["name"]==sys.argv[1]))' "$1" <<< "$json"; }

tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
for f in "carbon-linux-$ARCH" SHA256SUMS; do
  curl -fsSL "${auth[@]}" -H 'Accept: application/octet-stream' -o "$tmp/$f" "$(asset_url "$f")"
done
(cd "$tmp" && grep " carbon-linux-$ARCH\$" SHA256SUMS | sha256sum -c --quiet) || { echo "checksum mismatch: not installed"; exit 1; }
mkdir -p "$DIR"
install -m 755 "$tmp/carbon-linux-$ARCH" "$DIR/carbon"
echo "installed $("$DIR/carbon" --version) to $DIR/carbon"
case ":$PATH:" in *":$DIR:"*) ;; *) echo "add $DIR to PATH:  export PATH=\"$DIR:\$PATH\"" ;; esac
