package webui

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ThinTake/sandboxd/internal/auth"
	"github.com/ThinTake/sandboxd/internal/terminal"
	"github.com/ThinTake/sandboxd/internal/tools/files"
)

func newPreferencesTestServer(t *testing.T, prefs *PreferencesStore) *httptest.Server {
	t.Helper()
	workspace := t.TempDir()
	manager := terminal.NewManager(terminal.Options{
		ShellBin:           testShellBin(t),
		WorkspaceDir:       workspace,
		AllowExternalPaths: false,
		MaxTabs:            1,
	})
	api, err := New(Options{
		Terminals:   manager,
		PathGuard:   files.NewPathGuard(workspace, false),
		Preferences: prefs,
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
		_ = manager.Shutdown(t.Context())
	})
	return server
}

func decodePreferencesBody(t *testing.T, resp *http.Response) preferencesResponse {
	t.Helper()
	var body preferencesResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode preferences body: %v", err)
	}
	return body
}

func TestPreferencesEndpointsRoundTrip(t *testing.T) {
	persistPath := filepath.Join(t.TempDir(), "config", "sandboxd", "preferences.json")
	store := NewPreferencesStore(persistPath)
	server := newPreferencesTestServer(t, store)

	resp := settingsRequest(t, server, http.MethodGet, "/api/v1/settings/preferences", "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET preferences status = %d: %s", resp.StatusCode, body)
	}
	got := decodePreferencesBody(t, resp)
	if got.WordWrap || got.MarkdownOpenMode != MarkdownOpenEdit || !got.Persistent {
		t.Fatalf("GET preferences = %+v, want defaults with persistence", got)
	}

	resp = settingsRequest(t, server, http.MethodPut, "/api/v1/settings/preferences",
		`{"word_wrap":true,"markdown_open_mode":"preview"}`, true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT preferences status = %d: %s", resp.StatusCode, body)
	}
	got = decodePreferencesBody(t, resp)
	if !got.WordWrap || got.MarkdownOpenMode != MarkdownOpenPreview {
		t.Fatalf("PUT preferences = %+v, want word_wrap=true preview", got)
	}

	reloaded := NewPreferencesStore(persistPath)
	if prefs := reloaded.Get(); !prefs.WordWrap || prefs.MarkdownOpenMode != MarkdownOpenPreview {
		t.Fatalf("persisted preferences = %+v, want word_wrap=true preview", prefs)
	}

	resp = settingsRequest(t, server, http.MethodPut, "/api/v1/settings/preferences",
		`{"word_wrap":false,"markdown_open_mode":"edit"}`, true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT reset preferences status = %d: %s", resp.StatusCode, body)
	}
	got = decodePreferencesBody(t, resp)
	if got.WordWrap || got.MarkdownOpenMode != MarkdownOpenEdit {
		t.Fatalf("reset preferences = %+v, want word_wrap=false edit", got)
	}
}

func TestPreferencesPutRejectsInvalidValues(t *testing.T) {
	persistPath := filepath.Join(t.TempDir(), "preferences.json")
	store := NewPreferencesStore(persistPath)
	server := newPreferencesTestServer(t, store)

	resp := settingsRequest(t, server, http.MethodPut, "/api/v1/settings/preferences",
		`{"word_wrap":true,"markdown_open_mode":"split"}`, true)
	if resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("invalid mode status = %d: %s, want 400", resp.StatusCode, body)
	}
	if prefs := store.Get(); prefs.WordWrap || prefs.MarkdownOpenMode != MarkdownOpenEdit {
		t.Fatalf("store changed after rejected PUT: %+v", prefs)
	}
	if _, err := os.Stat(persistPath); !os.IsNotExist(err) {
		t.Fatalf("persist file exists after rejected PUT (err=%v)", err)
	}

	resp = settingsRequest(t, server, http.MethodPut, "/api/v1/settings/preferences", `{not json`, true)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed JSON status = %d, want 400", resp.StatusCode)
	}
}

func TestPreferencesEndpointsRequireAuthAndStore(t *testing.T) {
	server := newPreferencesTestServer(t, NewPreferencesStore(""))
	resp := settingsRequest(t, server, http.MethodGet, "/api/v1/settings/preferences", "", false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET status = %d, want 401", resp.StatusCode)
	}
	resp = settingsRequest(t, server, http.MethodPut, "/api/v1/settings/preferences", `{}`, false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated PUT status = %d, want 401", resp.StatusCode)
	}

	env := newTestEnv(t, 1, false)
	if resp := env.request(t, http.MethodGet, "/api/v1/settings/preferences", nil, "", true); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("nil-store GET status = %d, want 503", resp.StatusCode)
	}
	resp = env.request(t, http.MethodPut, "/api/v1/settings/preferences", nil, "application/json", true)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("nil-store PUT status = %d, want 503", resp.StatusCode)
	}
}

func TestPreferencesStoreFallsBackOnCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := NewPreferencesStore(path)
	if prefs := store.Get(); prefs.WordWrap || prefs.MarkdownOpenMode != MarkdownOpenEdit {
		t.Fatalf("corrupt file preferences = %+v, want defaults", prefs)
	}
	if _, err := store.Set(Preferences{WordWrap: true, MarkdownOpenMode: MarkdownOpenPreview}); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	reloaded := NewPreferencesStore(path)
	if prefs := reloaded.Get(); !prefs.WordWrap || prefs.MarkdownOpenMode != MarkdownOpenPreview {
		t.Fatalf("reloaded preferences = %+v, want saved values", prefs)
	}
}
