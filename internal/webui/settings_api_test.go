package webui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ThinTake/sandboxd/internal/agentenv"
	"github.com/ThinTake/sandboxd/internal/auth"
	"github.com/ThinTake/sandboxd/internal/terminal"
	"github.com/ThinTake/sandboxd/internal/tools/files"
)

func newSettingsTestServer(t *testing.T, store *agentenv.Store) *httptest.Server {
	t.Helper()
	workspace := t.TempDir()
	manager := terminal.NewManager(terminal.Options{
		ShellBin:           testShellBin(t),
		WorkspaceDir:       workspace,
		AllowExternalPaths: false,
		MaxTabs:            1,
	})
	api, err := New(Options{
		Terminals: manager,
		PathGuard: files.NewPathGuard(workspace, false),
		PathStore: store,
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

func settingsRequest(t *testing.T, server *httptest.Server, method, path, body string, authenticated bool) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, server.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if authenticated {
		req.Header.Set("Authorization", "Bearer "+webuiTestKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

type shellPathBody struct {
	ExtraPathDirs []string `json:"extra_path_dirs"`
	EffectivePath string   `json:"effective_path"`
	Persistent    bool     `json:"persistent"`
}

func decodeShellPathBody(t *testing.T, resp *http.Response) shellPathBody {
	t.Helper()
	var body shellPathBody
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode shell-path body: %v", err)
	}
	return body
}

func TestShellPathEndpointsRoundTrip(t *testing.T) {
	initial := t.TempDir()
	persistPath := filepath.Join(t.TempDir(), "agent-path.json")
	store, err := agentenv.NewStore([]string{initial}, persistPath)
	if err != nil {
		t.Fatal(err)
	}
	server := newSettingsTestServer(t, store)

	resp := settingsRequest(t, server, http.MethodGet, "/api/v1/settings/shell-path", "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET shell-path status = %d: %s", resp.StatusCode, body)
	}
	got := decodeShellPathBody(t, resp)
	if !reflect.DeepEqual(got.ExtraPathDirs, []string{initial}) {
		t.Fatalf("GET extra_path_dirs = %v, want [%s]", got.ExtraPathDirs, initial)
	}
	if !strings.HasPrefix(got.EffectivePath, initial) {
		t.Errorf("effective_path = %q, want prefix %q", got.EffectivePath, initial)
	}
	if !got.Persistent {
		t.Error("persistent = false, want true (store has a persist path)")
	}

	// PUT replaces the directories, persisted to disk.
	newDir := t.TempDir()
	putBody, _ := json.Marshal(map[string]any{"extra_path_dirs": []string{newDir, initial}})
	resp = settingsRequest(t, server, http.MethodPut, "/api/v1/settings/shell-path", string(putBody), true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT shell-path status = %d: %s", resp.StatusCode, body)
	}
	got = decodeShellPathBody(t, resp)
	want := []string{newDir, initial}
	if !reflect.DeepEqual(got.ExtraPathDirs, want) {
		t.Fatalf("PUT extra_path_dirs = %v, want %v", got.ExtraPathDirs, want)
	}
	if got := store.Dirs(); !reflect.DeepEqual(got, want) {
		t.Errorf("store dirs after PUT = %v, want %v", got, want)
	}
	reloaded, err := agentenv.NewStore(nil, persistPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Dirs(); !reflect.DeepEqual(got, want) {
		t.Errorf("persisted dirs = %v, want %v", got, want)
	}

	// Clearing works too.
	resp = settingsRequest(t, server, http.MethodPut, "/api/v1/settings/shell-path", `{"extra_path_dirs":[]}`, true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT clear status = %d: %s", resp.StatusCode, body)
	}
	got = decodeShellPathBody(t, resp)
	if len(got.ExtraPathDirs) != 0 {
		t.Errorf("after clear extra_path_dirs = %v, want empty", got.ExtraPathDirs)
	}
}

func TestShellPathPutRejectsInvalidDirs(t *testing.T) {
	store, err := agentenv.NewStore(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	server := newSettingsTestServer(t, store)

	resp := settingsRequest(t, server, http.MethodPut, "/api/v1/settings/shell-path", `{"extra_path_dirs":["relative/bin"]}`, true)
	if resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT relative status = %d: %s, want 400", resp.StatusCode, body)
	}
	if got := store.Dirs(); len(got) != 0 {
		t.Errorf("store changed after rejected PUT: %v", got)
	}

	resp = settingsRequest(t, server, http.MethodPut, "/api/v1/settings/shell-path", `{not json`, true)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT malformed JSON status = %d, want 400", resp.StatusCode)
	}
}

func TestShellPathEndpointsRequireAuth(t *testing.T) {
	store, err := agentenv.NewStore(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	server := newSettingsTestServer(t, store)

	resp := settingsRequest(t, server, http.MethodGet, "/api/v1/settings/shell-path", "", false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET status = %d, want 401", resp.StatusCode)
	}
	resp = settingsRequest(t, server, http.MethodPut, "/api/v1/settings/shell-path", `{"extra_path_dirs":[]}`, false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated PUT status = %d, want 401", resp.StatusCode)
	}
}

func TestShellPathEndpointsNilStore503(t *testing.T) {
	env := newTestEnv(t, 1, false)
	if resp := env.request(t, http.MethodGet, "/api/v1/settings/shell-path", nil, "", true); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("nil-store GET status = %d, want 503", resp.StatusCode)
	}
	resp := env.request(t, http.MethodPut, "/api/v1/settings/shell-path", strings.NewReader(`{"extra_path_dirs":[]}`), "application/json", true)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("nil-store PUT status = %d, want 503", resp.StatusCode)
	}
	// Other routes unaffected by the missing store.
	if resp := env.request(t, http.MethodGet, "/api/v1/terminals", nil, "", true); resp.StatusCode != http.StatusOK {
		t.Fatalf("terminals with nil path store status = %d, want 200", resp.StatusCode)
	}
}
