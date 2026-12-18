#!/bin/sh
# Installs Node.js (with npm/npx/corepack) for the agent user from the
# official tarball.
#
# The tree goes to ~/.local/node; node/npm/npx/corepack are linked
# into $NPM_CONFIG_PREFIX/bin (default ~/.npm-global/bin, already on
# the image PATH), so they work in new terminals, the shell tool, and
# code_run immediately. Everything lives under the agent's home
# directory, so in Docker it persists on the /home/agent volume
# across container recreations.
#
# Idempotent: exits 0 without changes when Node is already present.
# Set FORCE=1 to reinstall (also the way to upgrade: bump NODE_VERSION).
set -eu

NODE_VERSION="${NODE_VERSION:-22.14.0}"
NODE_DEST="$HOME/.local/node"
PREFIX_BIN="${NPM_CONFIG_PREFIX:-$HOME/.npm-global}/bin"

if [ -z "${FORCE:-}" ] && [ -x "$NODE_DEST/bin/node" ]; then
    echo "node already installed: $("$NODE_DEST/bin/node" --version)"
    exit 0
fi

case "$(uname -m)" in
    x86_64)        NODEARCH=x64 ;;
    aarch64|arm64) NODEARCH=arm64 ;;
    *) echo "install-node: unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Downloading Node.js ${NODE_VERSION} (linux-${NODEARCH})..."
# .tar.gz (not .tar.xz): the slim image ships gzip but not xz-utils.
curl -fL --progress-bar "https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-${NODEARCH}.tar.gz" -o "$tmp/node.tar.gz"

echo "Extracting Node.js to ${NODE_DEST}..."
rm -rf "$NODE_DEST"
mkdir -p "$HOME/.local" "$PREFIX_BIN"
tar -xzf "$tmp/node.tar.gz" -C "$HOME/.local"
mv "$HOME/.local/node-v${NODE_VERSION}-linux-${NODEARCH}" "$NODE_DEST"

ln -sf "$NODE_DEST/bin/node" "$PREFIX_BIN/node"
ln -sf "$NODE_DEST/lib/node_modules/npm/bin/npm-cli.js" "$PREFIX_BIN/npm"
ln -sf "$NODE_DEST/lib/node_modules/npm/bin/npx-cli.js" "$PREFIX_BIN/npx"
ln -sf "$NODE_DEST/lib/node_modules/corepack/dist/corepack.js" "$PREFIX_BIN/corepack"

"$PREFIX_BIN/node" --version
"$PREFIX_BIN/npm" --version
echo "node installed: $PREFIX_BIN is on PATH"
