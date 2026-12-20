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
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ThinTake/sandboxd/internal/activity"
	"github.com/ThinTake/sandboxd/internal/agentenv"
	"github.com/ThinTake/sandboxd/internal/auth"
	"github.com/ThinTake/sandboxd/internal/config"
	"github.com/ThinTake/sandboxd/internal/mcpserver"
	"github.com/ThinTake/sandboxd/internal/terminal"
	"github.com/ThinTake/sandboxd/internal/tools/code"
	"github.com/ThinTake/sandboxd/internal/tools/files"
	"github.com/ThinTake/sandboxd/internal/tools/shell"
	"github.com/ThinTake/sandboxd/internal/webui"
)

const (
	shutdownTimeout  = 10 * time.Second
	minAPIKeyWarning = 16
)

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
	warnStartupSecurity(cfg)
	// Remove API keys from the process environment map once loaded so child
	// processes (and anything inspecting os.Environ) do not inherit them.
	_ = os.Unsetenv(config.EnvAPIKey)
	_ = os.Unsetenv(config.EnvAuthAPIKeys)
	_ = os.Unsetenv(config.EnvAuthOIDCClientSecret)

	envStore, err := newAgentEnvStore(cfg)
	if err != nil {
		return err
	}
	router, err := newRouterWithState(cfg, configuredToolGroups(cfg, envStore), envStore)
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

// newAgentEnvStore builds the shared extra-PATH store: seeded from
// tools.shell.extra_path_dirs, with any previously UI-saved value (in
// ~/.sandboxd/agent-path.json — on the persistent /home/agent volume in
// Docker) taking precedence. The same instance is shared by the shell
// and code tool groups, the terminal manager, and the web UI settings
// API, so a UI change applies to the next spawned command immediately.
func newAgentEnvStore(cfg *config.Config) (*agentenv.Store, error) {
	store, err := agentenv.NewStore(cfg.Tools.Shell.ExtraPathDirs, agentPathStateFile(cfg))
	if err != nil {
		return nil, fmt.Errorf("configure agent PATH settings: %w", err)
	}
	return store, nil
}

// agentPathStateFile is where web UI PATH saves persist across restarts.
func agentPathStateFile(cfg *config.Config) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".sandboxd", "agent-path.json")
	}
	return filepath.Join(cfg.Server.LogDir, "agent-path.json")
}

// webUIPreferencesFile is where web UI preferences persist across restarts
// (on the persistent /home/agent volume in Docker).
func webUIPreferencesFile(cfg *config.Config) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "sandboxd", "preferences.json")
	}
	return filepath.Join(cfg.Server.LogDir, "webui-preferences.json")
}

// webUIWorkspaceFile is where the active web UI workspace directory and
// per-workspace editor snapshots persist across restarts.
func webUIWorkspaceFile(cfg *config.Config) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "sandboxd", "workspace.json")
	}
	return filepath.Join(cfg.Server.LogDir, "webui-workspace.json")
}

// ephemeralAgentEnvStore builds a non-persisting store from cfg for callers
// that do not supply the shared store (tests). Invalid configured dirs
// yield nil (inherit PATH) rather than failing construction.
func ephemeralAgentEnvStore(cfg *config.Config) *agentenv.Store {
	store, err := agentenv.NewStore(cfg.Tools.Shell.ExtraPathDirs, "")
	if err != nil {
		return nil
	}
	return store
}

// configuredToolGroups returns the production tool groups selected by cfg.
// Each phase appends its group here behind the existing tools.<group>.enabled
// flag without restructuring the router. envStore is the shared extra-PATH
// store; nil builds an ephemeral one seeded from cfg (no persistence and
// no web UI sharing — production wiring always passes the shared store).
func configuredToolGroups(cfg *config.Config, envStore *agentenv.Store) []mcpserver.GroupSpec {
	if cfg == nil {
		return nil
	}
	if envStore == nil {
		envStore = ephemeralAgentEnvStore(cfg)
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
				PathStore:      envStore,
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
				PathStore:      envStore,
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
	// envPath is the shared extra-PATH store behind the web UI shell PATH
	// settings and every spawned agent process.
	envPath *agentenv.Store
}

// newRouter builds the HTTP surface used by the existing tests.
func newRouter(cfg *config.Config) (http.Handler, error) {
	envStore, err := newAgentEnvStore(cfg)
	if err != nil {
		return nil, err
	}
	router, err := newRouterWithState(cfg, configuredToolGroups(cfg, envStore), envStore)
	if err != nil {
		return nil, err
	}
	return router.handler, nil
}

// newRouterWithGroups builds the HTTP router and MCP server for the given tool
// groups. Callers that build groups with a shared envStore must pass the
// same instance here so web UI PATH changes reach those groups; nil builds
// an ephemeral store seeded from cfg for the web UI/terminal only.
func newRouterWithGroups(cfg *config.Config, groups []mcpserver.GroupSpec, envStore *agentenv.Store) (http.Handler, *mcpserver.Server, error) {
	router, err := newRouterWithState(cfg, groups, envStore)
	if err != nil {
		return nil, nil, err
	}
	return router.handler, router.mcp, nil
}

// newRouterWithState builds the HTTP router, MCP server, and (when the web UI
// is enabled) the terminal manager. The MCP endpoint and every web UI API route
// except login/status are wrapped in the same authenticator. A nil envStore
// builds an ephemeral one seeded from cfg; a nil groups slice builds the
// production groups from cfg.
func newRouterWithState(cfg *config.Config, groups []mcpserver.GroupSpec, envStore *agentenv.Store) (*routerState, error) {
	if cfg == nil {
		return nil, errors.New("config is required")
	}
	if envStore == nil {
		envStore = ephemeralAgentEnvStore(cfg)
	}
	if groups == nil {
		groups = configuredToolGroups(cfg, envStore)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz)
	csrf := http.NewCrossOriginProtection()

	var authenticator auth.Authenticator
	var oidcAuthenticator *auth.OIDCAuthenticator
	switch cfg.Auth.Mode {
	case config.AuthModeBearer:
		bearer, err := auth.NewBearerAuthenticator(
			cfg.Auth.APIKeys,
			auth.WithSecureCookies(cfg.Auth.SecureCookies),
		)
		if err != nil {
			return nil, fmt.Errorf("configure bearer auth: %w", err)
		}
		authenticator = bearer
		mux.Handle("POST /api/v1/auth/login", csrf.Handler(bearer.LoginHandler()))
		mux.Handle("POST /api/v1/auth/logout", csrf.Handler(auth.RequireAuth(bearer, bearer.LogoutHandler())))
		mux.Handle("GET /api/v1/auth/status", bearer.StatusHandler())
	case config.AuthModeOIDC:
		oidcAuth, err := auth.NewOIDCAuthenticator(context.Background(), auth.OIDCConfig{
			Issuer:                cfg.Auth.OIDC.Issuer,
			ClientID:              cfg.Auth.OIDC.ClientID,
			ClientSecret:          cfg.Auth.OIDC.ClientSecret,
			PublicURL:             cfg.Auth.OIDC.PublicURL,
			Scopes:                cfg.Auth.OIDC.Scopes,
			MCPAudience:           cfg.Auth.OIDC.MCPAudience,
			MCPScopes:             cfg.Auth.OIDC.MCPScopes,
			PostLogoutRedirectURI: cfg.Auth.OIDC.PostLogoutRedirectURI,
			BackchannelLogout:     cfg.Auth.OIDC.BackchannelLogout,
			SecureCookies:         cfg.Auth.SecureCookies,
		})
		if err != nil {
			return nil, fmt.Errorf("configure oidc auth: %w", err)
		}
		oidcAuthenticator = oidcAuth
		authenticator = oidcAuth
		mux.Handle("GET /api/v1/auth/oidc/login", oidcAuth.LoginHandler())
		mux.Handle("GET /api/v1/auth/oidc/callback", oidcAuth.CallbackHandler())
		mux.Handle("POST /api/v1/auth/logout", csrf.Handler(auth.RequireAuth(oidcAuth, oidcAuth.LogoutHandler())))
		mux.Handle("GET /api/v1/auth/status", oidcAuth.StatusHandler())
		if cfg.Auth.OIDC.BackchannelLogout {
			mux.Handle("POST /api/v1/auth/oidc/backchannel-logout", oidcAuth.BackchannelLogoutHandler())
		}
		oidcAuth.RegisterMCPMetadata(mux)
	case config.AuthModeNone:
		slog.Warn("authentication disabled (auth.mode=none); development use only")
		authenticator = auth.NoopAuthenticator{}
		mux.HandleFunc("GET /api/v1/auth/status", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "mode": "none", "method": "none"})
		})
		mux.Handle("POST /api/v1/auth/logout", csrf.Handler(auth.RequireAuth(authenticator, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		}))))
	default:
		return nil, fmt.Errorf("unsupported auth.mode %q", cfg.Auth.Mode)
	}

	mcpServer, err := mcpserver.New(groups)
	if err != nil {
		return nil, err
	}
	// /mcp requires a Bearer API key (never browser session cookies) and only
	// accepts ?api_key= when explicitly opted in via auth.allow_query_key.
	// In OIDC mode /mcp requires an OAuth access token; cookies and query
	// tokens are never accepted.
	// The activity middleware sits INSIDE the auth wrapper so unauthenticated
	// requests never create activity events; the same store backs the web UI
	// Monitor API (and recording continues harmlessly in memory when the web
	// UI is disabled).
	activityStore := activity.NewStore()
	var mcpHandler http.Handler = activity.Middleware(activityStore, mcpServer.Handler())
	switch {
	case oidcAuthenticator != nil:
		mcpHandler = oidcAuthenticator.RequireMCPBearer(mcpHandler)
	case cfg.Auth.AllowQueryKey:
		mcpHandler = auth.RequireAPIKeyWithQueryKey(authenticator, mcpHandler, "api_key")
	default:
		mcpHandler = auth.RequireAPIKey(authenticator, mcpHandler)
	}
	mux.Handle(mcpserver.Endpoint, mcpHandler)

	state := &routerState{handler: mux, mcp: mcpServer, activity: activityStore, envPath: envStore}

	// Phase 4: terminal REST/WS and file-manager REST are mounted only when
	// tools.web_ui.enabled is true. With the flag off these paths are absent
	// and therefore 404.
	if cfg.Tools.WebUI.Enabled {
		terminals := terminal.NewManager(terminal.Options{
			ShellBin:           cfg.Tools.Shell.ShellBin,
			WorkspaceDir:       cfg.Server.WorkspaceDir,
			AllowExternalPaths: cfg.Tools.Files.AllowExternalPaths,
			MaxTabs:            cfg.Tools.WebUI.MaxTerminalTabs,
			PathStore:          envStore,
		})
		// Let the process list badge MCP background shell jobs and the
		// Settings installs drive the same shell group; groups are built
		// elsewhere, so fish the shell group out here.
		var jobPIDs func() map[int]bool
		var shellGroup *shell.Group
		for _, spec := range groups {
			if provider, ok := spec.Group.(interface{ LiveJobPIDs() map[int]bool }); ok {
				jobPIDs = provider.LiveJobPIDs
			}
			if g, ok := spec.Group.(*shell.Group); ok {
				shellGroup = g
			}
		}
		api, err := webui.New(webui.Options{
			Terminals:      terminals,
			PathGuard:      files.NewPathGuard(cfg.Server.WorkspaceDir, cfg.Tools.Files.AllowExternalPaths),
			MaxUploadBytes: cfg.Tools.WebUI.MaxUploadBytes,
			Activity:       activityStore,
			PathStore:      envStore,
			Preferences:    webui.NewPreferencesStore(webUIPreferencesFile(cfg)),
			Workspace:      webui.NewWorkspaceStore(cfg.Server.WorkspaceDir, webUIWorkspaceFile(cfg), cfg.Tools.Files.AllowExternalPaths),
			JobPIDs:        jobPIDs,
			Toolchains:     shellGroup,
		})
		if err != nil {
			_ = mcpServer.Shutdown(context.Background())
			return nil, err
		}
		api.Register(mux, func(next http.Handler) http.Handler {
			return csrf.Handler(auth.RequireAuth(authenticator, next))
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

func warnStartupSecurity(cfg *config.Config) {
	if cfg == nil {
		return
	}
	if cfg.Auth.Mode == config.AuthModeNone && !isLoopbackListen(cfg.Server.Listen) {
		slog.Warn("auth.mode=none on a non-loopback listener exposes unauthenticated shell/file access", "listen", cfg.Server.Listen)
	}
	for i, key := range cfg.Auth.APIKeys {
		if len(key) < minAPIKeyWarning || key == "dev-change-me" {
			slog.Warn("configured API key is short or a known dev default; use a long random secret", "index", i)
		}
	}
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	return host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")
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
