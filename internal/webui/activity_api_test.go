package webui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ThinTake/sandboxd/internal/activity"
	"github.com/ThinTake/sandboxd/internal/auth"
	"github.com/ThinTake/sandboxd/internal/terminal"
	"github.com/ThinTake/sandboxd/internal/tools/files"
)

func newActivityTestServer(t *testing.T, store *activity.Store) *httptest.Server {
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
		Activity:  store,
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

func activityRequest(t *testing.T, server *httptest.Server, method, path string, authenticated bool) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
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

type activityListBody struct {
	Events    []activity.Event `json:"events"`
	LatestSeq uint64           `json:"latest_seq"`
}

func TestActivityEndpointsShapeAndClear(t *testing.T) {
	store := activity.NewStore()
	store.RecordClientConnected("my-client 0.1.0")
	id := store.RecordStart("shell", "my-client 0.1.0", "command=echo hi")
	store.RecordComplete(id, activity.StatusSucceeded, 42*time.Millisecond, "", "hi")
	server := newActivityTestServer(t, store)

	resp := activityRequest(t, server, http.MethodGet, "/api/v1/activity", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET activity status = %d: %s", resp.StatusCode, body)
	}
	var list activityListBody
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if list.LatestSeq != 3 || len(list.Events) != 3 {
		t.Fatalf("list = %+v, want latest_seq 3 with 3 events", list)
	}
	if list.Events[0].Kind != activity.KindClientConnected || list.Events[0].ArgsSummary != "my-client 0.1.0" {
		t.Fatalf("first event = %+v, want client.connected", list.Events[0])
	}
	if list.Events[2].Kind != activity.KindToolCompleted || list.Events[2].Tool != "shell" || list.Events[2].DurationMS != 42 {
		t.Fatalf("completed event = %+v", list.Events[2])
	}

	// since/limit paging.
	resp = activityRequest(t, server, http.MethodGet, "/api/v1/activity?since=1&limit=1", true)
	list = activityListBody{}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || len(list.Events) != 1 || list.Events[0].Seq != 3 {
		t.Fatalf("since/limit list = %+v (status %d), want newest seq 3 only", list, resp.StatusCode)
	}

	// Bad params -> 400.
	for _, path := range []string{
		"/api/v1/activity?since=-1",
		"/api/v1/activity?since=abc",
		"/api/v1/activity?limit=0",
		"/api/v1/activity?limit=abc",
	} {
		if resp := activityRequest(t, server, http.MethodGet, path, true); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", path, resp.StatusCode)
		}
	}
	// Oversized limit clamps instead of erroring.
	if resp := activityRequest(t, server, http.MethodGet, "/api/v1/activity?limit=9999", true); resp.StatusCode != http.StatusOK {
		t.Errorf("GET oversized limit status = %d, want 200", resp.StatusCode)
	}

	// DELETE clears.
	resp = activityRequest(t, server, http.MethodDelete, "/api/v1/activity", true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE activity status = %d, want 200", resp.StatusCode)
	}
	var cleared map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&cleared); err != nil {
		t.Fatal(err)
	}
	if cleared["cleared"] != true {
		t.Fatalf("DELETE body = %v, want cleared:true", cleared)
	}
	resp = activityRequest(t, server, http.MethodGet, "/api/v1/activity", true)
	list = activityListBody{}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list.Events) != 0 || list.Events == nil || list.LatestSeq != 3 {
		t.Fatalf("after DELETE list = %+v, want empty events with latest_seq still 3", list)
	}
	if store.Count() != 0 {
		t.Fatalf("store count after DELETE = %d, want 0", store.Count())
	}
}

func TestActivityEndpointsRequireAuth(t *testing.T) {
	store := activity.NewStore()
	store.RecordClientConnected("my-client 0.1.0")
	server := newActivityTestServer(t, store)

	if resp := activityRequest(t, server, http.MethodGet, "/api/v1/activity", false); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET status = %d, want 401", resp.StatusCode)
	}
	if resp := activityRequest(t, server, http.MethodDelete, "/api/v1/activity", false); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated DELETE status = %d, want 401", resp.StatusCode)
	}
	if store.Count() != 1 {
		t.Fatalf("unauthenticated DELETE cleared the store: count = %d, want 1", store.Count())
	}
}

func TestActivityEndpointsNilStore503(t *testing.T) {
	env := newTestEnv(t, 1, false)
	if resp := env.request(t, http.MethodGet, "/api/v1/activity", nil, "", true); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("nil-store GET status = %d, want 503", resp.StatusCode)
	}
	if resp := env.request(t, http.MethodDelete, "/api/v1/activity", nil, "", true); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("nil-store DELETE status = %d, want 503", resp.StatusCode)
	}
	// Other routes unaffected by the missing store.
	if resp := env.request(t, http.MethodGet, "/api/v1/terminals", nil, "", true); resp.StatusCode != http.StatusOK {
		t.Fatalf("terminals with nil activity store status = %d, want 200", resp.StatusCode)
	}
}
