#!/bin/sh
# Installs a minimal Rust toolchain (rustc/cargo) for the agent user.
#
# Installs via rustup into $CARGO_HOME (default ~/.cargo), whose bin/
# directory is already on the image PATH, so `rustc`/`cargo` work in
# new terminals, the shell tool, and code_run immediately. The
# toolchain itself lives in $RUSTUP_HOME (default ~/.rustup) under the
# agent's home directory, so in Docker it persists on the /home/agent
# volume across container recreations.
#
# Idempotent: exits 0 without changes when rustc is already present.
# Set FORCE=1 to reinstall/upgrade in place.
set -eu

CARGO_HOME="${CARGO_HOME:-$HOME/.cargo}"
RUSTUP_HOME="${RUSTUP_HOME:-$HOME/.rustup}"
# Pin a specific toolchain (e.g. 1.82.0); default tracks stable.
RUST_TOOLCHAIN="${RUST_TOOLCHAIN:-stable}"
export CARGO_HOME RUSTUP_HOME

if [ -z "${FORCE:-}" ] && [ -x "$CARGO_HOME/bin/rustc" ]; then
    echo "rust already installed: $("$CARGO_HOME/bin/rustc" --version)"
    exit 0
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# Download first, then run: a failed/partial download must not leave a
# half-executed installer behind.
echo "Downloading rustup installer..."
curl -fL --progress-bar --proto '=https' --tlsv1.2 https://sh.rustup.rs -o "$tmp/rustup-init.sh"
echo "Installing Rust toolchain ${RUST_TOOLCHAIN} (minimal profile) via rustup..."
# --profile minimal: rustc + cargo + std only (no docs/rustfmt/clippy).
# --no-modify-path: the image PATH already contains $CARGO_HOME/bin;
#                   never edit shell profiles from a script like this.
sh "$tmp/rustup-init.sh" -y --profile minimal --no-modify-path --default-toolchain "$RUST_TOOLCHAIN"

"$CARGO_HOME/bin/rustc" --version
"$CARGO_HOME/bin/cargo" --version
echo "rust installed: $CARGO_HOME/bin is on PATH"
