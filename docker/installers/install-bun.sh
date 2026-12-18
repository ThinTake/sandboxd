#!/bin/sh
# Installs Bun from the official GitHub release zip.
#
# The binary goes to ~/.bun/bin/bun and is linked into
# $NPM_CONFIG_PREFIX/bin (default ~/.npm-global/bin, already on the image
# PATH), so `bun` works in new terminals, the shell tool, and code_run
# immediately. Everything lives under the agent's home directory, so in
# Docker it persists on the /home/agent volume across container
# recreations.
#
# Idempotent: exits 0 without changes when Bun is already present.
# Set FORCE=1 to reinstall (also the way to upgrade/downgrade: bump
# BUN_VERSION; "latest" tracks the newest release).
set -eu

BUN_VERSION="${BUN_VERSION:-latest}"
BUN_HOME="$HOME/.bun"
PREFIX_BIN="${NPM_CONFIG_PREFIX:-$HOME/.npm-global}/bin"

if [ -z "${FORCE:-}" ] && [ -x "$BUN_HOME/bin/bun" ]; then
    echo "bun already installed: $("$BUN_HOME/bin/bun" --version)"
    exit 0
fi

case "$(uname -m)" in
    x86_64)        BUNARCH=x64 ;;
    aarch64|arm64) BUNARCH=aarch64 ;;
    *) echo "install-bun: unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

if [ "$BUN_VERSION" = "latest" ]; then
    url="https://github.com/oven-sh/bun/releases/latest/download/bun-linux-${BUNARCH}.zip"
else
    url="https://github.com/oven-sh/bun/releases/download/bun-v${BUN_VERSION#v}/bun-linux-${BUNARCH}.zip"
fi

echo "Downloading Bun ${BUN_VERSION} (linux-${BUNARCH})..."
curl -fL --progress-bar "$url" -o "$tmp/bun.zip"

echo "Extracting Bun to ${BUN_HOME}..."
rm -rf "$BUN_HOME"
mkdir -p "$BUN_HOME/bin" "$PREFIX_BIN" "$tmp/extract"
unzip -q -o "$tmp/bun.zip" -d "$tmp/extract"
install -m 0755 "$tmp/extract/bun-linux-${BUNARCH}/bun" "$BUN_HOME/bin/bun"
ln -sf "$BUN_HOME/bin/bun" "$PREFIX_BIN/bun"

"$PREFIX_BIN/bun" --version
echo "bun installed: $PREFIX_BIN is on PATH"
