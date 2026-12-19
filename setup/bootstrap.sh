#!/usr/bin/env bash
# One-time user-level environment setup. Runs as `agent` on the first boot
# with fresh /workspace and /home/agent volumes. The container entrypoint
# writes ~/.config/sandboxd/bootstrap.done after this script exits 0, so later
# container rebuilds skip it. Do not call sudo here: APT packages belong in
# packages.list (the root entrypoint installs them on every fresh container).
set -euo pipefail

clone_or_pull() {
  local url="$1" dir="$2"
  if [ -d "$dir/.git" ]; then
    echo "Updating $dir"
    git -C "$dir" pull --ff-only
  else
    echo "Cloning $url -> $dir"
    mkdir -p "$(dirname "$dir")"
    git clone "$url" "$dir"
  fi
}

# --- GitHub repos -----------------------------------------------------------
# clone_or_pull https://github.com/your-user/your-repo.git /workspace/your-repo

# --- Language toolchains (installed into /home/agent, already on PATH) ------
# install-node
# install-go
# install-rust
# install-bun

# --- Python / Node packages -------------------------------------------------
# pip install --user -r /workspace/your-repo/requirements.txt
# npm install -g your-cli
# uv tool install your-tool
