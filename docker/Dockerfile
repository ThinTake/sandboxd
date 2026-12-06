# syntax=docker/dockerfile:1

# Stage 1: build the Svelte frontend. Vite is configured (web/vite.config.ts)
# to emit into ../internal/webui/dist relative to the web/ directory, which
# is where the Go embed in internal/webui/embed.go expects the bundle.
FROM node:22-slim AS web-builder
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
# Overlay the frontend bundle built in stage 1. The host's committed
# internal/webui/dist is excluded via .dockerignore, so a stale host bundle
# can never leak into the image; only this fresh build is embedded.
COPY --from=web-builder /internal/webui/dist ./internal/webui/dist
RUN CGO_ENABLED=0 go build -o /out/sandboxd ./cmd/sandboxd

# Stage 3 (toolchain source only): current Rust for the runtime.
FROM rust:1-bookworm AS rust-builder

# Stage 4: runtime.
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
        vim \
        htop \
        procps \
        less \
        unzip \
        sqlite3 \
        tree \
    && rm -rf /var/lib/apt/lists/*

# In-container `go` (used by the code_run tool) must be >= 1.25, which
# Debian bookworm's golang-go is not. Copy the toolchain built with above
# instead of installing Debian's older Go.
COPY --from=go-builder /usr/local/go /usr/local/go

# Node.js 22 (from the web-builder stage) instead of Debian bookworm's old
# nodejs/npm (v18). Copy the binary + library tree, then recreate the
# npm/npx/corepack symlinks (COPY would dereference them and break their
# relative requires).
COPY --from=web-builder /usr/local/bin/node /usr/local/bin/node
COPY --from=web-builder /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -sf ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -sf ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx \
    && ln -sf ../lib/node_modules/corepack/dist/corepack.js /usr/local/bin/corepack

# Rust (rustc/cargo) from the official Rust image's toolchain. RUSTUP_HOME
# points at the copied toolchain below; CARGO_HOME stays under /home/agent
# (set in ENV) so the agent's registry/cache are user-writable.
COPY --from=rust-builder /usr/local/rustup /usr/local/rustup
COPY --from=rust-builder /usr/local/cargo /usr/local/cargo

# uv (modern Python package/project manager) single binaries.
COPY --from=ghcr.io/astral-sh/uv:latest /uv /usr/local/bin/uv
COPY --from=ghcr.io/astral-sh/uv:latest /uvx /usr/local/bin/uvx

# Non-root user owning the workspace and its home directory.
RUN groupadd --gid 1000 agent \
    && useradd --uid 1000 --gid 1000 --create-home --home-dir /home/agent --shell /bin/bash agent \
    && install -d -o agent -g agent -m 0755 /workspace \
    && chown -R agent:agent /home/agent /workspace

# Passwordless sudo for apt-get/dpkg only, so the agent can install OS
# packages through the shell tool without unrestricted root.
COPY docker/sudoers-agent /etc/sudoers.d/agent
RUN chmod 0440 /etc/sudoers.d/agent

# Daemon binary owned by root:root 0755 so the agent user cannot overwrite
# or tamper with it.
COPY --from=go-builder /out/sandboxd /usr/local/bin/sandboxd
RUN chown root:root /usr/local/bin/sandboxd && chmod 0755 /usr/local/bin/sandboxd

# User-space package installs (npm global, pip --user, uv cache, Go module
# bin, Cargo) land under /home/agent without root. PIP_BREAK_SYSTEM_PACKAGES
# opts out of Debian's PEP 668 block so `pip install` (user site) works in
# this disposable sandbox; venvs remain the isolated option.
ENV HOME=/home/agent \
    NPM_CONFIG_PREFIX=/home/agent/.npm-global \
    PIP_USER=1 \
    PIP_BREAK_SYSTEM_PACKAGES=1 \
    UV_CACHE_DIR=/home/agent/.cache/uv \
    GOPATH=/home/agent/go \
    CARGO_HOME=/home/agent/.cargo \
    RUSTUP_HOME=/usr/local/rustup \
    PATH=/home/agent/.npm-global/bin:/home/agent/go/bin:/home/agent/.cargo/bin:/usr/local/cargo/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin

USER agent
# Remember HTTPS git credentials: the `store` helper saves them (0600) in
# ~/.git-credentials after the first prompted pull/push, instead of asking
# every time. Persist /home/agent (a volume under Compose) to keep them
# across container recreation. The file is plaintext — prefer SSH keys or
# scoped tokens, and delete the file to forget credentials.
RUN git config --global credential.helper store
WORKDIR /workspace
EXPOSE 8080
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/sandboxd"]
