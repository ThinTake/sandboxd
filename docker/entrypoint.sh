#!/usr/bin/env bash
# Root startup wrapper for the sandbox container. Installs packages from the
# read-only setup mount, runs the one-time agent bootstrap, then drops to the
# agent user before exec'ing sandboxd. Setup failures are logged and do not
# stop the daemon from starting.
set -uo pipefail

SETUP_DIR="${SANDBOXD_SETUP_DIR:-/etc/sandboxd/setup}"
PACKAGES_FILE="$SETUP_DIR/packages.list"
BOOTSTRAP_FILE="$SETUP_DIR/bootstrap.sh"
AGENT_USER="agent"
AGENT_HOME="/home/agent"
AGENT_UID="$(id -u "$AGENT_USER")"
AGENT_GID="$(id -g "$AGENT_USER")"
BOOTSTRAP_DONE="$AGENT_HOME/.config/sandboxd/bootstrap.done"

log() { printf '[setup] %s\n' "$*"; }

run_as_agent() {
  setpriv --reuid="$AGENT_UID" --regid="$AGENT_GID" --init-groups "$@"
}

install_packages() {
  [ -r "$PACKAGES_FILE" ] || return 0

  local -a packages=() missing=()
  local line pkg
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    [[ "$line" =~ ^[[:space:]]*([^#[:space:]]+) ]] || continue
    pkg="${BASH_REMATCH[1]}"
    if [[ ! "$pkg" =~ ^[a-z0-9][a-z0-9+.-]*$ ]]; then
      log "ignoring invalid package name: $pkg"
      continue
    fi
    packages+=("$pkg")
  done < "$PACKAGES_FILE"

  [ "${#packages[@]}" -gt 0 ] || return 0

  for pkg in "${packages[@]}"; do
    if [ "$(dpkg-query -W -f='${Status}' "$pkg" 2>/dev/null)" != "install ok installed" ]; then
      missing+=("$pkg")
    fi
  done
  if [ "${#missing[@]}" -eq 0 ]; then
    log "all listed APT packages are already installed"
    return 0
  fi

  log "installing APT packages: ${missing[*]}"
  if ! DEBIAN_FRONTEND=noninteractive apt-get update -qq || \
     ! DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "${missing[@]}"; then
    log "APT package setup failed; continuing startup"
    return 1
  fi
  rm -rf /var/lib/apt/lists/*
}

run_bootstrap() {
  [ -r "$BOOTSTRAP_FILE" ] || return 0
  if [ -e "$BOOTSTRAP_DONE" ]; then
    log "persistent setup already completed ($BOOTSTRAP_DONE)"
    return 0
  fi

  log "running persistent setup as $AGENT_USER"
  if run_as_agent env HOME="$AGENT_HOME" USER="$AGENT_USER" LOGNAME="$AGENT_USER" \
      GIT_TERMINAL_PROMPT=0 bash "$BOOTSTRAP_FILE"; then
    if run_as_agent mkdir -p "$(dirname "$BOOTSTRAP_DONE")" && \
       run_as_agent touch "$BOOTSTRAP_DONE"; then
      log "persistent setup completed"
    else
      log "persistent setup succeeded but could not write $BOOTSTRAP_DONE"
    fi
  else
    log "persistent setup failed; it will retry on the next container start"
  fi
}

install_packages || true
run_bootstrap || true

exec setpriv --reuid="$AGENT_UID" --regid="$AGENT_GID" --init-groups /usr/local/bin/sandboxd
