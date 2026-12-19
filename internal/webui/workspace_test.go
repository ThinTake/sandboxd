package webui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ThinTake/sandboxd/internal/auth"
	"github.com/ThinTake/sandboxd/internal/terminal"
	"github.com/ThinTake/sandboxd/internal/tools/files"
)

func newWorkspaceTestServer(t *testing.T, initial string, store *WorkspaceStore, allowExternal bool) *httptest.Server {
	t.Helper()
	manager := terminal.NewManager(terminal.Options{
		ShellBin:           testShellBin(t),
		WorkspaceDir:       initial,
		AllowExternalPaths: allowExternal,
		MaxTabs:            2,
	})
	api, err := New(Options{
		Terminals: manager,
		PathGuard: files.NewPathGuard(initial, allowExternal),
		Workspace: store,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	bearer, err := auth.NewBearerAuthenticator([]string{webuiTestKey})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	api.Register(mux, func(next http.Handler) http.Handler {
		return auth.RequireAuth(bearer, next)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), webuiTimeout)
		defer cancel()
		_ = manager.Shutdown(ctx)
	})
	return server
}

func TestWorkspaceEndpointsRoundTripAndPersistence(t *testing.T) {
	initial := t.TempDir()
	other := t.TempDir()
	writeWorkspaceFile(t, filepath.Join(other, "other.txt"), "other\n")
	persistPath := filepath.Join(t.TempDir(), "config", "sandboxd", "workspace.json")
	store := NewWorkspaceStore(initial, persistPath, true)
	server := newWorkspaceTestServer(t, initial, store, true)

	resp := settingsRequest(t, server, http.MethodGet, "/api/v1/workspace", "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET workspace status = %d: %s", resp.StatusCode, body)
	}
	info := decodeResponse[WorkspaceInfo](t, resp)
	if info.WorkspaceDir != store.Info().DefaultDir || info.DefaultDir == "" || !info.Persistent {
		t.Fatalf("GET workspace = %+v, want default dir with persistence", info)
	}
	if info.WorkspaceDir != files.NewPathGuard(initial, true).Workspace() {
		t.Fatalf("initial workspace_dir = %q, want %q", info.WorkspaceDir, files.NewPathGuard(initial, true).Workspace())
	}

	resp = settingsRequest(t, server, http.MethodGet, "/api/v1/workspace/state", "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET workspace state status = %d: %s", resp.StatusCode, body)
	}
	state := decodeResponse[workspaceStateResponse](t, resp)
	if string(state.State) != "null" {
		t.Fatalf("initial state = %s, want null", state.State)
	}

	stateBody := `{"version":1,"docs":[{"id":"d1","path":"` + strings.ReplaceAll(filepath.Join(other, "other.txt"), `\`, `\\`) + `"}]}`
	resp = settingsRequest(t, server, http.MethodPut, "/api/v1/workspace/state", stateBody, true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT workspace state status = %d: %s", resp.StatusCode, body)
	}
	resp = settingsRequest(t, server, http.MethodGet, "/api/v1/workspace/state", "", true)
	state = decodeResponse[workspaceStateResponse](t, resp)
	if normalizeJSON(t, state.State) != normalizeJSON(t, json.RawMessage(stateBody)) {
		t.Fatalf("GET state = %s, want %s", state.State, stateBody)
	}

	resp = settingsRequest(t, server, http.MethodPut, "/api/v1/workspace",
		`{"workspace_dir":"`+strings.ReplaceAll(other, `\`, `\\`)+`"}`, true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT workspace status = %d: %s", resp.StatusCode, body)
	}
	info = decodeResponse[WorkspaceInfo](t, resp)
	if info.WorkspaceDir != store.Dir() {
		t.Fatalf("PUT workspace_dir = %q, want %q", info.WorkspaceDir, store.Dir())
	}

	// Relative paths now resolve against the new active workspace.
	resp = settingsRequest(t, server, http.MethodGet, "/api/v1/files?path=", "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("list after switch status = %d: %s", resp.StatusCode, body)
	}
	listing := decodeResponse[struct {
		Path    string      `json:"path"`
		Entries []fileEntry `json:"entries"`
	}](t, resp)
	if listing.Path != info.WorkspaceDir {
		t.Fatalf("list path = %q, want %q", listing.Path, info.WorkspaceDir)
	}
	found := false
	for _, entry := range listing.Entries {
		if entry.Name == "other.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("listing after switch = %+v, want other.txt", listing.Entries)
	}

	// New terminals default to the active workspace.
	resp = settingsRequest(t, server, http.MethodPost, "/api/v1/terminals", `{"title":"new"}`, true)
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("create terminal status = %d: %s", resp.StatusCode, body)
	}
	term := decodeResponse[terminal.Info](t, resp)
	if term.Cwd != info.WorkspaceDir {
		t.Fatalf("terminal cwd = %q, want active workspace %q", term.Cwd, info.WorkspaceDir)
	}

	// State is stored per workspace: the new directory starts empty.
	resp = settingsRequest(t, server, http.MethodGet, "/api/v1/workspace/state", "", true)
	state = decodeResponse[workspaceStateResponse](t, resp)
	if string(state.State) != "null" {
		t.Fatalf("state in new workspace = %s, want null", state.State)
	}
	otherState := `{"version":1,"docs":[]}`
	if resp := settingsRequest(t, server, http.MethodPut, "/api/v1/workspace/state", otherState, true); resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT other state status = %d: %s", resp.StatusCode, body)
	}

	// Restarting with the same file restores the active directory and states.
	reloaded := NewWorkspaceStore(initial, persistPath, true)
	if reloaded.Dir() != info.WorkspaceDir {
		t.Fatalf("reloaded dir = %q, want %q", reloaded.Dir(), info.WorkspaceDir)
	}
	if got := normalizeJSON(t, reloaded.State()); got != normalizeJSON(t, json.RawMessage(otherState)) {
		t.Fatalf("reloaded state = %s, want %s", reloaded.State(), otherState)
	}

	// Switching back restores the original workspace's saved state.
	if _, err := store.Switch(initial); err != nil {
		t.Fatalf("switch back error = %v", err)
	}
	if got := normalizeJSON(t, store.State()); got != normalizeJSON(t, json.RawMessage(stateBody)) {
		t.Fatalf("original workspace state = %s, want %s", store.State(), stateBody)
	}
}

func normalizeJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestWorkspaceSwitchValidation(t *testing.T) {
	initial := t.TempDir()
	inside := filepath.Join(initial, "sub")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	file := filepath.Join(initial, "file.txt")
	writeWorkspaceFile(t, file, "x")

	store := NewWorkspaceStore(initial, "", false)
	server := newWorkspaceTestServer(t, initial, store, false)
	initialDir := store.Dir()

	tests := []struct {
		name string
		path string
	}{
		{name: "outside workspace", path: outside},
		{name: "relative path", path: "sub"},
		{name: "file path", path: file},
		{name: "missing path", path: filepath.Join(initial, "missing")},
		{name: "empty path", path: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload, _ := json.Marshal(map[string]string{"workspace_dir": tt.path})
			resp := settingsRequest(t, server, http.MethodPut, "/api/v1/workspace", string(payload), true)
			if resp.StatusCode != http.StatusBadRequest {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("status = %d: %s, want 400", resp.StatusCode, body)
			}
			if store.Dir() != initialDir {
				t.Fatalf("workspace changed after rejected switch: %q", store.Dir())
			}
		})
	}

	payload, _ := json.Marshal(map[string]string{"workspace_dir": inside})
	resp := settingsRequest(t, server, http.MethodPut, "/api/v1/workspace", string(payload), true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("switch inside workspace status = %d: %s", resp.StatusCode, body)
	}
	if store.Dir() != files.NewPathGuard(inside, false).Workspace() {
		t.Fatalf("dir after switch = %q, want %q", store.Dir(), inside)
	}
}

func TestWorkspaceStateValidationAndErrors(t *testing.T) {
	initial := t.TempDir()
	store := NewWorkspaceStore(initial, "", true)
	server := newWorkspaceTestServer(t, initial, store, true)

	for _, body := range []string{`not json`, `[]`, `{"x":`} {
		resp := settingsRequest(t, server, http.MethodPut, "/api/v1/workspace/state", body, true)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("PUT state %q status = %d, want 400", body, resp.StatusCode)
		}
	}
	tooLarge := `{"data":"` + strings.Repeat("x", maxWorkspaceStateBytes) + `"}`
	resp := settingsRequest(t, server, http.MethodPut, "/api/v1/workspace/state", tooLarge, true)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized state status = %d, want 413", resp.StatusCode)
	}

	resp = settingsRequest(t, server, http.MethodGet, "/api/v1/workspace", "", false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET workspace status = %d, want 401", resp.StatusCode)
	}
	resp = settingsRequest(t, server, http.MethodGet, "/api/v1/workspace/state", "", false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET state status = %d, want 401", resp.StatusCode)
	}

	env := newTestEnv(t, 1, false)
	if resp := env.request(t, http.MethodGet, "/api/v1/workspace", nil, "", true); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("nil-store GET workspace status = %d, want 503", resp.StatusCode)
	}
	if resp := env.request(t, http.MethodGet, "/api/v1/workspace/state", nil, "", true); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("nil-store GET state status = %d, want 503", resp.StatusCode)
	}
}

func TestWorkspaceBrowseDirsValidation(t *testing.T) {
	initial := t.TempDir()
	if err := os.MkdirAll(filepath.Join(initial, "beta", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(initial, "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, filepath.Join(initial, "file.txt"), "x")
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "outside-child"), 0o755); err != nil {
		t.Fatal(err)
	}

	store := NewWorkspaceStore(initial, "", false)
	server := newWorkspaceTestServer(t, initial, store, false)

	resp := settingsRequest(t, server, http.MethodGet, "/api/v1/workspace/browse", "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("browse root status = %d: %s", resp.StatusCode, body)
	}
	listing := decodeResponse[DirectoryListing](t, resp)
	if listing.Path != store.Dir() {
		t.Fatalf("browse path = %q, want %q", listing.Path, store.Dir())
	}
	if listing.Parent != "" {
		t.Fatalf("browse parent = %q, want empty when outside workspace is blocked", listing.Parent)
	}
	var names []string
	for _, dir := range listing.Directories {
		names = append(names, dir.Name)
	}
	if strings.Join(names, ",") != "alpha,beta" {
		t.Fatalf("browse directories = %v, want alpha,beta", names)
	}
	if len(listing.Shortcuts) != 1 || listing.Shortcuts[0].Label != "Workspace" || listing.Shortcuts[0].Path != store.Dir() {
		t.Fatalf("browse shortcuts = %+v, want only Workspace", listing.Shortcuts)
	}

	resp = settingsRequest(t, server, http.MethodGet,
		"/api/v1/workspace/browse?path="+url.QueryEscape(filepath.Join(initial, "beta")), "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("browse beta status = %d: %s", resp.StatusCode, body)
	}
	listing = decodeResponse[DirectoryListing](t, resp)
	if listing.Parent != store.Dir() {
		t.Fatalf("browse beta parent = %q, want %q", listing.Parent, store.Dir())
	}
	if len(listing.Directories) != 1 || listing.Directories[0].Name != "nested" {
		t.Fatalf("browse beta directories = %+v, want nested", listing.Directories)
	}

	for _, path := range []string{outside, filepath.Join(initial, "missing"), filepath.Join(initial, "file.txt")} {
		resp = settingsRequest(t, server, http.MethodGet,
			"/api/v1/workspace/browse?path="+url.QueryEscape(path), "", true)
		if resp.StatusCode != http.StatusBadRequest {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("browse %q status = %d: %s, want 400", path, resp.StatusCode, body)
		}
	}
	if resp := settingsRequest(t, server, http.MethodGet, "/api/v1/workspace/browse", "", false); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated browse status = %d, want 401", resp.StatusCode)
	}

	// External paths allowed: browsing outside the initial workspace works and
	// exposes the parent plus root/home shortcuts.
	externalStore := NewWorkspaceStore(initial, "", true)
	externalServer := newWorkspaceTestServer(t, initial, externalStore, true)
	resp = settingsRequest(t, externalServer, http.MethodGet,
		"/api/v1/workspace/browse?path="+url.QueryEscape(outside), "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("external browse status = %d: %s", resp.StatusCode, body)
	}
	listing = decodeResponse[DirectoryListing](t, resp)
	if listing.Path != outside || listing.Parent == "" {
		t.Fatalf("external browse = %+v, want path and parent", listing)
	}
	if len(listing.Directories) != 1 || listing.Directories[0].Name != "outside-child" {
		t.Fatalf("external browse directories = %+v, want outside-child", listing.Directories)
	}
	if len(listing.Shortcuts) < 2 {
		t.Fatalf("external browse shortcuts = %+v, want Workspace plus root/home", listing.Shortcuts)
	}

	env := newTestEnv(t, 1, false)
	if resp := env.request(t, http.MethodGet, "/api/v1/workspace/browse", nil, "", true); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("nil-store browse status = %d, want 503", resp.StatusCode)
	}
}

func TestWorkspaceStoreFallsBackOnInvalidPersistedDir(t *testing.T) {
	initial := t.TempDir()
	persistPath := filepath.Join(t.TempDir(), "workspace.json")
	// Outside the initial workspace while external paths are disallowed.
	outside := t.TempDir()
	data, _ := json.Marshal(workspaceFile{WorkspaceDir: outside, States: map[string]json.RawMessage{}})
	if err := os.WriteFile(persistPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	store := NewWorkspaceStore(initial, persistPath, false)
	if store.Dir() != files.NewPathGuard(initial, false).Workspace() {
		t.Fatalf("dir = %q, want fallback %q", store.Dir(), initial)
	}

	if err := os.WriteFile(persistPath, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	store = NewWorkspaceStore(initial, persistPath, true)
	if store.Dir() != files.NewPathGuard(initial, true).Workspace() {
		t.Fatalf("corrupt file dir = %q, want fallback %q", store.Dir(), initial)
	}
}
