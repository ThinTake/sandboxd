package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ThinTake/sandboxd/internal/auth"
)

const testAPIKey = "test-api-key"

type bearerRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (t *bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+t.token)
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func newAuthenticatedTestServer(t *testing.T, srv *Server) *httptest.Server {
	t.Helper()

	bearer, err := auth.NewBearerAuthenticator([]string{testAPIKey})
	if err != nil {
		t.Fatalf("NewBearerAuthenticator() error = %v", err)
	}

	mux := http.NewServeMux()
	mux.Handle(Endpoint, auth.RequireAuth(bearer, srv.Handler()))
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	return httpServer
}

func TestStreamableHTTPRequiresAuth(t *testing.T) {
	srv, err := New([]GroupSpec{{
		Group:   &stubGroup{name: "health", tools: []string{"health_ping"}},
		Enabled: true,
	}})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })

	httpServer := newAuthenticatedTestServer(t, srv)
	initializeBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`

	tests := []struct {
		name   string
		header string
	}{
		{name: "missing credentials"},
		{name: "invalid bearer", header: "Bearer wrong-key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, httpServer.URL+Endpoint, strings.NewReader(initializeBody))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("POST %s: %v", Endpoint, err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("POST %s status = %d, want 401", Endpoint, resp.StatusCode)
			}
			if got := resp.Header.Get("WWW-Authenticate"); !strings.Contains(got, "Bearer") {
				t.Errorf("WWW-Authenticate = %q, want Bearer challenge", got)
			}
		})
	}
}

func TestStreamableHTTPWithBearerListsAndCallsTools(t *testing.T) {
	health := &stubGroup{name: "health", tools: []string{"health_ping"}}
	code := &stubGroup{name: "code", tools: []string{"code_run"}}

	srv, err := New([]GroupSpec{
		{Group: health, Enabled: true},
		{Group: code, Enabled: false},
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })

	if code.registerCalls != 0 {
		t.Fatalf("disabled group Register calls = %d, want 0", code.registerCalls)
	}

	httpServer := newAuthenticatedTestServer(t, srv)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "sandboxd-test-client", Version: "0"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint:             httpServer.URL + Endpoint,
		HTTPClient:           &http.Client{Transport: &bearerRoundTripper{token: testAPIKey}},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("initialize over POST %s: %v", Endpoint, err)
	}
	t.Cleanup(func() { _ = session.Close() })

	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	names := make(map[string]bool, len(list.Tools))
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	if !names["health_ping"] {
		t.Errorf("tools/list = %v, want health_ping", names)
	}
	if names["code_run"] {
		t.Errorf("tools/list = %v, want code_run excluded for disabled group", names)
	}

	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "health_ping"})
	if err != nil {
		t.Fatalf("tools/call health_ping: %v", err)
	}
	if result.IsError {
		t.Fatalf("tools/call health_ping returned IsError: %v", result.GetError())
	}
	if len(result.Content) != 1 {
		t.Fatalf("tools/call content = %v, want one text item", result.Content)
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("tools/call content type = %T, want *mcp.TextContent", result.Content[0])
	}
	if text.Text != "health_ping ok" {
		t.Errorf("tools/call text = %q, want %q", text.Text, "health_ping ok")
	}
}

func TestServerShutdownDelegatesToRegistry(t *testing.T) {
	group := &stubGroup{name: "health", tools: []string{"health_ping"}}
	srv, err := New([]GroupSpec{{Group: group, Enabled: true}})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if err := srv.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if group.shutdownCalls != 1 {
		t.Errorf("group Shutdown calls = %d, want 1", group.shutdownCalls)
	}
}

func TestNewRejectsInvalidGroups(t *testing.T) {
	if _, err := New([]GroupSpec{{Group: nil, Enabled: true}}); err == nil {
		t.Fatal("New(nil group) error = nil, want error")
	}
}
