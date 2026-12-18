#!/bin/sh
# Installs Go for the agent user from the official tarball.
#
# The GOROOT tree goes to ~/.local/go; tiny wrapper scripts in
# $GOPATH/bin (default ~/go/bin, already on the image PATH) exec the
# real binaries, so `go`/`gofmt` work in new terminals, the shell
# tool, and code_run immediately. Everything lives under the agent's
# home directory, so in Docker it persists on the /home/agent volume
# across container recreations.
#
# Idempotent: exits 0 without changes when Go is already present.
# Set FORCE=1 to reinstall (also the way to upgrade: bump GO_VERSION).
set -eu

GO_VERSION="${GO_VERSION:-1.25.0}"
GOROOT_DEST="$HOME/.local/go"
GOPATH_BIN="${GOPATH:-$HOME/go}/bin"

if [ -z "${FORCE:-}" ] && [ -x "$GOROOT_DEST/bin/go" ]; then
    echo "go already installed: $("$GOROOT_DEST/bin/go" version)"
    exit 0
fi

case "$(uname -m)" in
    x86_64)        GOARCH=amd64 ;;
    aarch64|arm64) GOARCH=arm64 ;;
    *) echo "install-go: unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Downloading Go ${GO_VERSION} (linux-${GOARCH})..."
curl -fL --progress-bar "https://dl.google.com/go/go${GO_VERSION}.linux-${GOARCH}.tar.gz" -o "$tmp/go.tar.gz"

echo "Extracting Go to ${GOROOT_DEST}..."
rm -rf "$GOROOT_DEST"
mkdir -p "$HOME/.local" "$GOPATH_BIN"
# The tarball has a single top-level go/ directory.
tar -xzf "$tmp/go.tar.gz" -C "$HOME/.local"

for tool in go gofmt; do
    printf '#!/bin/sh\nexec "%s/bin/%s" "$@"\n' "$GOROOT_DEST" "$tool" > "$GOPATH_BIN/$tool"
    chmod +x "$GOPATH_BIN/$tool"
done

"$GOPATH_BIN/go" version
echo "go installed: $GOPATH_BIN is on PATH"
