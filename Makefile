# sandboxd developer targets (Linux/macOS shells; GNU/BSD make).
#
# Override with environment/make variables, e.g.:
#   make docker-run SANDBOX_API_KEY=my-secret PORT=18080

IMAGE ?= sandboxd:latest
PORT ?= 8080
# DEV DEFAULT ONLY: change SANDBOX_API_KEY before any real deployment.
SANDBOX_API_KEY ?= dev-change-me
WORKSPACE_DIR ?= $(CURDIR)/workspace

.PHONY: web build test docker-build docker-run

# Build the Svelte frontend into internal/webui/dist (go:embed path).
web:
	cd web && npm ci && npm run build

# Build the single-binary daemon (rebuilds the gitignored frontend bundle
# first so the embedded dist/ is always present and never stale).
build: web
	go build -o sandboxd ./cmd/sandboxd

# Go tests compile the embedded web UI, so build it first. Plain
# `go test ./...` works once `make web` has generated internal/webui/dist.
test: web
	go test ./...

docker-build:
	docker build -f docker/Dockerfile --build-arg AGENT_PASSWORD="$(SANDBOX_AGENT_PASSWORD)" -t $(IMAGE) .

# Run the published image. The API key is passed through the environment;
# bind a host workspace directory to /workspace and publish the daemon on
# loopback only by default.
docker-run:
	mkdir -p $(WORKSPACE_DIR)
	docker run --rm -it -p 127.0.0.1:$(PORT):8080 -e SANDBOX_API_KEY=$(SANDBOX_API_KEY) -v $(WORKSPACE_DIR):/workspace $(IMAGE)
