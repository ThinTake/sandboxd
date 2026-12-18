package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ThinTake/sandboxd/internal/activity"
	"github.com/ThinTake/sandboxd/internal/mcpserver"
)

// TestRouterActivityFeed verifies the production wiring end to end:
// the activity middleware inside the auth wrapper records initialize +
// tools/call traffic into the shared store behind GET /api/v1/activity,
// while unauthenticated MCP and activity requests record/return nothing.
func TestRouterActivityFeed(t *testing.T) {
	cfg := testConfig()
	cfg.Tools.WebUI.Enabled = true
	cfg.Server.WorkspaceDir = t.TempDir()
	state, err := newRouterWithState(cfg, []mcpserver.GroupSpec{
		{Group: &stubToolGroup{name: "stub", toolName: "echo"}, Enabled: true},
	}, nil)
	if err != nil {
		t.Fatalf("newRouterWithState() error = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		shutdownServices(ctx, state)
	})
	server := httptest.NewServer(state.handler)
	t.Cleanup(server.Close)

	postMCP := func(body, sessionID, authorization string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, server.URL+mcpserver.Endpoint, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /mcp: %v", err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"activity-test","version":"1.2.3"}}}`

	// Unauthenticated initialize: 401 and NO activity event (middleware is
	// inside the auth wrapper).
	resp := postMCP(initBody, "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated initialize status = %d, want 401", resp.StatusCode)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	if state.activity.Count() != 0 {
		t.Fatalf("unauthenticated initialize recorded %d events, want 0", state.activity.Count())
	}

	// Authenticated initialize: session header + client.connected event.
	resp = postMCP(initBody, "", "Bearer "+testAPIKey)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("initialize status = %d: %s", resp.StatusCode, body)
	}
	sessionID := resp.Header.Get("Mcp-Session-Id")
	if sessionID == "" {
		t.Fatal("initialize response has no Mcp-Session-Id header")
	}
	_, _ = io.Copy(io.Discard, resp.Body)

	// notifications/initialized: no event.
	resp = postMCP(`{"jsonrpc":"2.0","method":"notifications/initialized"}`, sessionID, "Bearer "+testAPIKey)
	_, _ = io.Copy(io.Discard, resp.Body)

	// tools/call on the session: started+completed with the client label.
	resp = postMCP(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{}}}`, sessionID, "Bearer "+testAPIKey)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("tools/call status = %d: %s", resp.StatusCode, body)
	}
	_, _ = io.Copy(io.Discard, resp.Body)

	evs := state.activity.List(0, 0)
	if len(evs) != 3 {
		t.Fatalf("recorded events = %+v, want connected+started+completed", evs)
	}
	if evs[0].Kind != activity.KindClientConnected || evs[0].ArgsSummary != "activity-test 1.2.3" {
		t.Fatalf("connected event = %+v", evs[0])
	}
	if evs[1].Kind != activity.KindToolStarted || evs[1].Tool != "echo" || evs[1].Client != "activity-test 1.2.3" {
		t.Fatalf("started event = %+v", evs[1])
	}
	if evs[2].Kind != activity.KindToolCompleted || evs[2].Status != activity.StatusSucceeded || evs[2].ID != evs[1].ID {
		t.Fatalf("completed event = %+v", evs[2])
	}
	if !strings.Contains(evs[2].ResultSummary, "echo ok") {
		t.Fatalf("completed result_summary = %q, want SDK text result", evs[2].ResultSummary)
	}

	// The same store backs GET /api/v1/activity (Bearer-authed here; the
	// browser uses the login cookie against the same protect wrapper).
	req, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/activity", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	listResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/activity status = %d, want 200", listResp.StatusCode)
	}
	var list struct {
		Events    []activity.Event `json:"events"`
		LatestSeq uint64           `json:"latest_seq"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list.Events) != 3 || list.LatestSeq != state.activity.LatestSeq() {
		t.Fatalf("activity API list = %+v, want 3 events latest_seq=%d", list, state.activity.LatestSeq())
	}

	// Unauthenticated activity read: 401.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/activity", nil)
	rec := httptest.NewRecorder()
	state.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/v1/activity status = %d, want 401", rec.Code)
	}
}
