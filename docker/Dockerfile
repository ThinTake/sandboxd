# syntax=docker/dockerfile:1

# Stage 1: build the SvelteKit frontend. vite.config.ts configures the static
# adapter (SPA fallback index.html, base /ui) to emit ../internal/webui/dist
# relative to web/, where the Go embed in internal/webui/embed.go expects it.
FROM node:24-slim AS web-builder
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Stage 2: build the Go daemon. go.mod requires Go 1.25 (go-sdk v1.9.0), so
# the builder is golang:1.25-bookworm (not the plan's original 1.24).
FROM golang:1.25-bookworm AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Overlay the frontend bundle built in stage 1. The host's generated
# internal/webui/dist is excluded via .dockerignore, so a stale host bundle
# can never leak into the image; only this fresh build is embedded.
COPY --from=web-builder /internal/webui/dist ./internal/webui/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/sandboxd ./cmd/sandboxd

# Stage 3: runtime.
#
# Language toolchains (Go, Node, Rust) are deliberately NOT baked in —
# that was ~1GB of the image. Instead the image ships small installer
# scripts (docker/installers/) and the daemon exposes an
# `install_toolchain` MCP tool (shell group) that runs them on
# demand. Each script installs into a directory already on PATH under
# /home/agent, so an installed toolchain works everywhere (shell,
# code_run, terminals) and persists on the home volume. Python 3 and
# bash remain preinstalled.
FROM debian:bookworm-slim AS runtime
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        tini \
        bash \
        ca-certificates \
        curl \
        git \
        ripgrep \
        sudo \
        build-essential \
        python3 \
        python3-pip \
        python3-venv \
        jq \
        htop \
        procps \
        less \
        unzip \
        sqlite3 \
        tree \
    && rm -rf /var/lib/apt/lists/*

# Toolchain installer scripts (see Stage 3 comment): on-demand
# Go/Node/Rust installs into /home/agent. Symlinked as install-go /
# install-node / install-rust so the agent (or a human in a terminal)
# can run them directly; the install_toolchain MCP tool runs the
# same scripts by absolute path. chmod because a Windows checkout
# does not preserve exec bits.
COPY docker/installers/ /usr/local/lib/sandboxd/installers/
RUN chmod 0755 /usr/local/lib/sandboxd/installers/install-go.sh \
        /usr/local/lib/sandboxd/installers/install-node.sh \
        /usr/local/lib/sandboxd/installers/install-rust.sh \
        /usr/local/lib/sandboxd/installers/install-bun.sh \
    && ln -sf ../lib/sandboxd/installers/install-go.sh /usr/local/bin/install-go \
    && ln -sf ../lib/sandboxd/installers/install-node.sh /usr/local/bin/install-node \
    && ln -sf ../lib/sandboxd/installers/install-rust.sh /usr/local/bin/install-rust \
    && ln -sf ../lib/sandboxd/installers/install-bun.sh /usr/local/bin/install-bun

# uv (modern Python package/project manager) single binaries.
COPY --from=ghcr.io/astral-sh/uv:latest /uv /usr/local/bin/uv
COPY --from=ghcr.io/astral-sh/uv:latest /uvx /usr/local/bin/uvx

# Build-time password for the agent user. Compose passes SANDBOX_AGENT_PASSWORD
# here (or use --build-arg AGENT_PASSWORD=... with plain docker build). When
# empty the account stays locked, so the restricted sudo commands below cannot
# be used until the image is rebuilt with a password.
ARG AGENT_PASSWORD=""

# Non-root user owning the workspace and its home directory.
RUN groupadd --gid 1000 agent \
    && useradd --uid 1000 --gid 1000 --create-home --home-dir /home/agent --shell /bin/bash agent \
    && install -d -o agent -g agent -m 0755 /workspace \
    && chown -R agent:agent /home/agent /workspace

# Set the agent password, or keep the account locked when no password was
# supplied. Sudo authenticates against this password.
RUN if [ -n "$AGENT_PASSWORD" ]; then \
        printf 'agent:%s\n' "$AGENT_PASSWORD" | chpasswd; \
    else \
        passwd -l agent; \
    fi

# Password-protected sudo for apt-get/apt/dpkg only (no NOPASSWD; per-TTY auth
# cached for 15 minutes). Sudoers syntax is validated at build time.
COPY docker/sudoers-agent /etc/sudoers.d/agent
RUN chmod 0440 /etc/sudoers.d/agent && /usr/sbin/visudo -cf /etc/sudoers.d/agent

# Root startup wrapper: installs packages from the read-only setup mount, runs
# the one-time user bootstrap, then drops to the agent user for sandboxd.
COPY docker/entrypoint.sh /usr/local/bin/sandboxd-entrypoint
RUN chown root:root /usr/local/bin/sandboxd-entrypoint \
    && chmod 0755 /usr/local/bin/sandboxd-entrypoint

# Daemon binary owned by root:root 0755 so the agent user cannot overwrite
# or tamper with it.
COPY --from=go-builder /out/sandboxd /usr/local/bin/sandboxd
RUN chown root:root /usr/local/bin/sandboxd && chmod 0755 /usr/local/bin/sandboxd

# User-space package installs (npm global, pip --user, uv cache, Go module
# bin, Cargo) land under /home/agent without root. The first three PATH
# entries are exactly where the on-demand toolchain installers put
# their binaries (see docker/installers/), so an installed Go/Node/Rust
# works without any PATH changes. PIP_BREAK_SYSTEM_PACKAGES opts out of
# Debian's PEP 668 block so `pip install` (user site) works in this
# disposable sandbox; venvs remain the isolated option.
ENV HOME=/home/agent \
    NPM_CONFIG_PREFIX=/home/agent/.npm-global \
    PIP_USER=1 \
    PIP_BREAK_SYSTEM_PACKAGES=1 \
    UV_CACHE_DIR=/home/agent/.cache/uv \
    GOPATH=/home/agent/go \
    CARGO_HOME=/home/agent/.cargo \
    RUSTUP_HOME=/home/agent/.rustup \
    PATH=/home/agent/.npm-global/bin:/home/agent/go/bin:/home/agent/.cargo/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin

USER agent
# Remember HTTPS git credentials: the `store` helper saves them (0600) in
# ~/.git-credentials after the first prompted pull/push, instead of asking
# every time. Persist /home/agent (a volume under Compose) to keep them
# across container recreation. The file is plaintext — prefer SSH keys or
# scoped tokens, and delete the file to forget credentials.
RUN git config --global credential.helper store
# The entrypoint starts as root to run setup, then drops back to agent.
USER root
WORKDIR /workspace
EXPOSE 8080
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/sandboxd-entrypoint"]
