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

# Stage 3: runtime.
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
        python3-venv \
        nodejs \
        npm \
    && rm -rf /var/lib/apt/lists/*

# In-container `go` (used by the code_run tool) must be >= 1.25, which
# Debian bookworm's golang-go is not. Copy the toolchain built with above
# instead of installing Debian's older Go.
COPY --from=go-builder /usr/local/go /usr/local/go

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
# bin, Cargo) land under /home/agent without root.
ENV HOME=/home/agent \
    NPM_CONFIG_PREFIX=/home/agent/.npm-global \
    PIP_USER=1 \
    UV_CACHE_DIR=/home/agent/.cache/uv \
    GOPATH=/home/agent/go \
    CARGO_HOME=/home/agent/.cargo \
    PATH=/home/agent/.npm-global/bin:/home/agent/go/bin:/home/agent/.cargo/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin

USER agent
WORKDIR /workspace
EXPOSE 8080
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/sandboxd"]
