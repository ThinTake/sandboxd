// Command sandboxd is the sandboxd daemon entrypoint: it loads configuration,
// wires authentication, serves the HTTP API, and shuts down gracefully.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/yourorg/sandboxd/internal/activity"
	"github.com/yourorg/sandboxd/internal/auth"
	"github.com/yourorg/sandboxd/internal/config"
	"github.com/yourorg/sandboxd/internal/mcpserver"
	"github.com/yourorg/sandboxd/internal/terminal"
	"github.com/yourorg/sandboxd/internal/tools/code"
	"github.com/yourorg/sandboxd/internal/tools/files"
	"github.com/yourorg/sandboxd/internal/tools/shell"
	"github.com/yourorg/sandboxd/internal/webui"
)

const shutdownTimeout = 10 * time.Second

func main() {
	if err := run(); err != nil {
		slog.Error("sandboxd exited", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	router, err := newRouterWithState(cfg, configuredToolGroups(cfg))
	if err != nil {
		return err
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		shutdownServices(shutdownCtx, router)
	}()

	server := &http.Server{
		Addr:              cfg.Server.Listen,
		Handler:           router.handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		slog.Info("sandboxd listening",
			"addr", cfg.Server.Listen,
			"auth_mode", cfg.Auth.Mode,
			"workspace_dir", cfg.Server.WorkspaceDir,
			"log_dir", cfg.Server.LogDir,
		)
		serveErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("listen on %s: %w", cfg.Server.Listen, err)
	case <-ctx.Done():
		slog.Info("shutdown signal received, draining connections")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	if err := server.Shutdown(shutdownCtx); err != nil {
		cancel()
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	cancel()

	mcpShutdownCtx, cancelMCP := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancelMCP()
	shutdownServices(mcpShutdownCtx, router)
	slog.Info("sandboxd stopped")
	return nil
}

// shutdownServices stops terminal sessions first (so their shells die before
// the process exits) and then the MCP tool groups.
func shutdownServices(ctx context.Context, router *routerState) {
	if router == nil {
		return
	}
	if router.terminals != nil {
		if err := router.terminals.Shutdown(ctx); err != nil {
			slog.Error("shut down terminal sessions", "error", err)
		}
	}
	if router.mcp != nil {
		if err := router.mcp.Shutdown(ctx); err != nil {
			slog.Error("shut down MCP tool groups", "error", err)
		}
	}
}

// configuredToolGroups returns the production tool groups selected by cfg.
// Each phase appends its group here behind the existing tools.<group>.enabled
// flag without restructuring the router.
func configuredToolGroups(cfg *config.Config) []mcpserver.GroupSpec {
	if cfg == nil {
		return nil
	}
	var groups []mcpserver.GroupSpec
	if cfg.Tools.Files.Enabled {
		groups = append(groups, mcpserver.GroupSpec{
			Group:   files.NewGroup(cfg.Server.WorkspaceDir, cfg.Tools.Files.AllowExternalPaths),
			Enabled: true,
		})
	}
	if cfg.Tools.Shell.Enabled {
		groups = append(groups, mcpserver.GroupSpec{
			Group: shell.NewGroup(shell.Options{
				WorkspaceDir:   cfg.Server.WorkspaceDir,
				LogDir:         cfg.Server.LogDir,
				ShellBin:       cfg.Tools.Shell.ShellBin,
				DefaultTimeout: time.Duration(cfg.Tools.Shell.DefaultTimeoutMs) * time.Millisecond,
				MaxOutputBytes: cfg.Tools.Shell.MaxOutputBytes,
			}),
			Enabled: true,
		})
	}
	if cfg.Tools.Code.Enabled {
		groups = append(groups, mcpserver.GroupSpec{
			Group: code.NewGroup(code.Options{
				WorkspaceDir:   cfg.Server.WorkspaceDir,
				DefaultTimeout: time.Duration(cfg.Tools.Code.DefaultTimeoutMs) * time.Millisecond,
				Runtimes:       cfg.Tools.Code.Runtimes,
			}),
			Enabled: true,
		})
	}
	return groups
}

// routerState bundles the HTTP handler with the services that need graceful
// shutdown.
type routerState struct {
	handler   http.Handler
	mcp       *mcpserver.Server
	terminals *terminal.Manager
	// activity is the shared in-memory MCP activity feed (middleware writes,
	// web UI API reads). Kept on the state so tests can assert on it.
	activity *activity.Store
}

// newRouter builds the HTTP surface used by the existing tests.
func newRouter(cfg *config.Config) (http.Handler, error) {
	router, err := newRouterWithState(cfg, configuredToolGroups(cfg))
	if err != nil {
		return nil, err
	}
	return router.handler, nil
}

// newRouterWithGroups builds the HTTP router and MCP server for the given tool
// groups. It keeps the Phase 0-3 signature for existing tests.
func newRouterWithGroups(cfg *config.Config, groups []mcpserver.GroupSpec) (http.Handler, *mcpserver.Server, error) {
	router, err := newRouterWithState(cfg, groups)
	if err != nil {
		return nil, nil, err
	}
	return router.handler, router.mcp, nil
}

// newRouterWithState builds the HTTP router, MCP server, and (when the web UI
// is enabled) the terminal manager. The MCP endpoint and every web UI API route
// except login/status are wrapped in the same authenticator.
func newRouterWithState(cfg *config.Config, groups []mcpserver.GroupSpec) (*routerState, error) {
	if cfg == nil {
		return nil, errors.New("config is required")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz)

	var authenticator auth.Authenticator
	switch cfg.Auth.Mode {
	case config.AuthModeBearer:
		bearer, err := auth.NewBearerAuthenticator(cfg.Auth.APIKeys)
		if err != nil {
			return nil, fmt.Errorf("configure bearer auth: %w", err)
		}
		authenticator = bearer
		mux.Handle("POST /api/v1/auth/login", bearer.LoginHandler())
		mux.Handle("POST /api/v1/auth/logout", auth.RequireAuth(bearer, bearer.LogoutHandler()))
		mux.Handle("GET /api/v1/auth/status", bearer.StatusHandler())
	case config.AuthModeNone:
		slog.Warn("authentication disabled (auth.mode=none); development use only")
		authenticator = auth.NoopAuthenticator{}
		mux.HandleFunc("GET /api/v1/auth/status", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "method": "none"})
		})
		mux.Handle("POST /api/v1/auth/logout", auth.RequireAuth(authenticator, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		})))
	default:
		return nil, fmt.Errorf("unsupported auth.mode %q", cfg.Auth.Mode)
	}

	mcpServer, err := mcpserver.New(groups)
	if err != nil {
		return nil, err
	}
	// /mcp additionally accepts the API key as ?api_key= for MCP clients that
	// cannot set an Authorization header; every other route keeps RequireAuth.
	// The activity middleware sits INSIDE the auth wrapper so unauthenticated
	// requests never create activity events; the same store backs the web UI
	// Monitor API (and recording continues harmlessly in memory when the web
	// UI is disabled).
	activityStore := activity.NewStore()
	mux.Handle(mcpserver.Endpoint, auth.RequireAuthWithQueryKey(authenticator, activity.Middleware(activityStore, mcpServer.Handler()), "api_key"))

	state := &routerState{handler: mux, mcp: mcpServer, activity: activityStore}

	// Phase 4: terminal REST/WS and file-manager REST are mounted only when
	// tools.web_ui.enabled is true. With the flag off these paths are absent
	// and therefore 404.
	if cfg.Tools.WebUI.Enabled {
		terminals := terminal.NewManager(terminal.Options{
			ShellBin:           cfg.Tools.Shell.ShellBin,
			WorkspaceDir:       cfg.Server.WorkspaceDir,
			AllowExternalPaths: cfg.Tools.Files.AllowExternalPaths,
			MaxTabs:            cfg.Tools.WebUI.MaxTerminalTabs,
		})
		api, err := webui.New(webui.Options{
			Terminals:      terminals,
			PathGuard:      files.NewPathGuard(cfg.Server.WorkspaceDir, cfg.Tools.Files.AllowExternalPaths),
			MaxUploadBytes: cfg.Tools.WebUI.MaxUploadBytes,
			Activity:       activityStore,
		})
		if err != nil {
			_ = mcpServer.Shutdown(context.Background())
			return nil, err
		}
		api.Register(mux, func(next http.Handler) http.Handler {
			return auth.RequireAuth(authenticator, next)
		})
		// Phase 5: serve the embedded Svelte bundle under /ui/ (and redirect
		// / -> /ui/). Static assets are intentionally unauthenticated; the
		// /api/v1/* routes above stay behind RequireAuth. When the web UI is
		// disabled neither route is mounted, so /ui/ 404s like the APIs.
		api.RegisterStatic(mux)
		state.terminals = terminals
	}

	return state, nil
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "ok\n")
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
