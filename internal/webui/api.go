// Package webui hosts the web-facing REST API and terminal websocket used by
// the Svelte UI, plus the embedded UI bundle itself (see embed.go).
package webui

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"github.com/ThinTake/sandboxd/internal/activity"
	"github.com/ThinTake/sandboxd/internal/agentenv"
	"github.com/ThinTake/sandboxd/internal/terminal"
	"github.com/ThinTake/sandboxd/internal/tools/files"
	"github.com/ThinTake/sandboxd/internal/tools/shell"
	"github.com/coder/websocket"
)

// Options configures the web UI API.
type Options struct {
	// Terminals is the PTY session manager. Required.
	Terminals *terminal.Manager
	// PathGuard resolves and constrains file-manager paths. Required.
	PathGuard *files.PathGuard
	// OriginPatterns enables additional cross-origin websocket clients. The
	// request host is always allowed, which covers the same-origin Svelte UI.
	OriginPatterns []string
	// MaxUploadBytes caps each uploaded file (not the whole multipart body).
	// Zero means unlimited.
	MaxUploadBytes int64
	// InsecureSkipVerify disables websocket origin checks. Leave false outside
	// tests; it is exposed only for embedders that terminate their own auth.
	InsecureSkipVerify bool
	// Activity is the shared MCP activity feed backing
	// GET/DELETE /api/v1/activity. It may be nil: the activity endpoints
	// then answer 503 while every other route keeps working (existing
	// embedders/tests that never adopted the feed are unaffected).
	Activity *activity.Store
	// PathStore is the shared extra-PATH store backing
	// GET/PUT /api/v1/settings/shell-path. It may be nil: the settings
	// endpoints then answer 503 while every other route keeps working.
	PathStore *agentenv.Store
	// Preferences backs GET/PUT /api/v1/settings/preferences. It may be nil:
	// those endpoints then answer 503 while every other route keeps working.
	Preferences *PreferencesStore
	// Workspace backs GET/PUT /api/v1/workspace and the per-workspace editor
	// snapshots under /api/v1/workspace/state. It may be nil: those endpoints
	// then answer 503 and the initial PathGuard workspace stays active.
	Workspace *WorkspaceStore
	// JobPIDs optionally returns the PIDs of running MCP background shell
	// jobs, so GET /api/v1/processes can badge them (and their descendants)
	// as "mcp-shell" instead of the generic daemon-descendant "mcp". It may
	// be nil: classification by daemon ancestry still applies.
	JobPIDs func() map[int]bool
	// Toolchains is the shell tool group backing the toolchain install
	// endpoints. It may be nil: those endpoints then answer 503 while every
	// other route keeps working.
	Toolchains *shell.Group
}

// API owns the web UI HTTP handlers.
type API struct {
	terminals      *terminal.Manager
	initialGuard   *files.PathGuard
	guardMu        sync.RWMutex
	guard          *files.PathGuard
	maxUploadBytes int64
	activity       *activity.Store
	pathStore      *agentenv.Store
	preferences    *PreferencesStore
	workspace      *WorkspaceStore
	jobPIDs        func() map[int]bool
	toolchains     *shell.Group
	acceptOptions  websocket.AcceptOptions
}

func (a *API) activeGuard() *files.PathGuard {
	a.guardMu.RLock()
	defer a.guardMu.RUnlock()
	return a.guard
}

func (a *API) setGuard(guard *files.PathGuard) {
	a.guardMu.Lock()
	a.guard = guard
	a.guardMu.Unlock()
}

// New validates dependencies and builds the API.
func New(opts Options) (*API, error) {
	if opts.Terminals == nil {
		return nil, errors.New("webui: terminal manager is required")
	}
	if opts.PathGuard == nil {
		return nil, errors.New("webui: path guard is required")
	}
	activeGuard := opts.PathGuard
	if opts.Workspace != nil {
		activeGuard = files.NewPathGuard(opts.Workspace.Dir(), opts.PathGuard.AllowExternal())
	}
	return &API{
		terminals:      opts.Terminals,
		initialGuard:   opts.PathGuard,
		guard:          activeGuard,
		maxUploadBytes: opts.MaxUploadBytes,
		activity:       opts.Activity,
		pathStore:      opts.PathStore,
		preferences:    opts.Preferences,
		workspace:      opts.Workspace,
		jobPIDs:        opts.JobPIDs,
		toolchains:     opts.Toolchains,
		acceptOptions: websocket.AcceptOptions{
			OriginPatterns:     opts.OriginPatterns,
			InsecureSkipVerify: opts.InsecureSkipVerify,
		},
	}, nil
}

// Register mounts every web UI route on mux. protect must wrap handlers with
// RequireAuth (or an equivalent); the API itself assumes all routes are
// protected. When protect is nil the handlers are mounted bare, which is only
// appropriate for tests.
func (a *API) Register(mux *http.ServeMux, protect func(http.Handler) http.Handler) {
	if protect == nil {
		protect = func(next http.Handler) http.Handler { return next }
	}
	mount := func(pattern string, handler http.HandlerFunc) {
		mux.Handle(pattern, protect(handler))
	}

	mount("GET /api/v1/terminals", a.handleTerminalList)
	mount("POST /api/v1/terminals", a.handleTerminalCreate)
	mount("PATCH /api/v1/terminals/{id}", a.handleTerminalRename)
	mount("DELETE /api/v1/terminals/{id}", a.handleTerminalDelete)
	mount("GET /api/v1/terminals/{id}/ws", a.handleTerminalWS)

	mount("GET /api/v1/files", a.handleFileList)
	mount("GET /api/v1/files/content", a.handleFileRead)
	mount("PUT /api/v1/files/content", a.handleFileWrite)
	mount("POST /api/v1/files/mkdir", a.handleFileMkdir)
	mount("POST /api/v1/files/upload", a.handleFileUpload)
	mount("POST /api/v1/files/rename", a.handleFileRename)
	mount("POST /api/v1/files/copy", a.handleFileCopy)
	mount("POST /api/v1/files/compress", a.handleFileCompress)
	mount("POST /api/v1/files/extract", a.handleFileExtract)
	mount("DELETE /api/v1/files", a.handleFileDelete)

	mount("GET /api/v1/git/status", a.handleGitStatus)
	mount("GET /api/v1/git/commits", a.handleGitCommits)
	mount("GET /api/v1/git/commits/{oid}", a.handleGitCommitDetail)
	mount("GET /api/v1/git/diff", a.handleGitDiff)
	mount("POST /api/v1/git/stage", a.handleGitStage)
	mount("POST /api/v1/git/unstage", a.handleGitUnstage)
	mount("POST /api/v1/git/discard", a.handleGitDiscard)
	mount("POST /api/v1/git/commit", a.handleGitCommit)
	mount("POST /api/v1/git/pull", a.handleGitPull)
	mount("POST /api/v1/git/push", a.handleGitPush)

	mount("GET /api/v1/activity", a.handleActivityList)
	mount("DELETE /api/v1/activity", a.handleActivityClear)

	mount("GET /api/v1/processes", a.handleProcessList)

	mount("GET /api/v1/toolchains", a.handleToolchainList)
	mount("POST /api/v1/toolchains/{name}/install", a.handleToolchainInstall)
	mount("POST /api/v1/toolchains/{name}/uninstall", a.handleToolchainUninstall)
	mount("GET /api/v1/toolchains/jobs/{job_id}", a.handleToolchainJob)

	mount("GET /api/v1/settings/shell-path", a.handleShellPathGet)
	mount("PUT /api/v1/settings/shell-path", a.handleShellPathPut)
	mount("GET /api/v1/settings/preferences", a.handlePreferencesGet)
	mount("PUT /api/v1/settings/preferences", a.handlePreferencesPut)
	mount("GET /api/v1/workspace", a.handleWorkspaceGet)
	mount("PUT /api/v1/workspace", a.handleWorkspacePut)
	mount("GET /api/v1/workspace/state", a.handleWorkspaceStateGet)
	mount("PUT /api/v1/workspace/state", a.handleWorkspaceStatePut)
	mount("GET /api/v1/workspace/browse", a.handleWorkspaceBrowse)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}
