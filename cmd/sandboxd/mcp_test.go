package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ThinTake/sandboxd/internal/config"
	"github.com/ThinTake/sandboxd/internal/mcpserver"
)

// stubToolGroup stands in for a later-phase group (for example the code group)
// so the production router, auth middleware, and MCP endpoint can be exercised
// without shipping a dummy tool in the daemon.
type stubToolGroup struct {
	name          string
	toolName      string
	registerCalls int
	shutdownCalls int
}

func (g *stubToolGroup) Name() string { return g.name }

func (g *stubToolGroup) Register(s *mcp.Server) error {
	g.registerCalls++
	s.AddTool(&mcp.Tool{
		Name:        g.toolName,
		Description: "stub tool " + g.toolName,
		InputSchema: json.RawMessage(`{"type":"object"}`),
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: g.toolName + " ok"}},
		}, nil
	})
	return nil
}

func (g *stubToolGroup) Shutdown(context.Context) error {
	g.shutdownCalls++
	return nil
}

type bearerRoundTripper struct {
	token string
}

func (t bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(clone)
}

// queryKeyRoundTripper appends the API key as ?api_key= and never sets an
// Authorization header, emulating MCP clients that cannot send headers.
type queryKeyRoundTripper struct {
	key string
}

func (t queryKeyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	url := *clone.URL
	query := url.Query()
	query.Set("api_key", t.key)
	url.RawQuery = query.Encode()
	clone.URL = &url
	return http.DefaultTransport.RoundTrip(clone)
}

func connectMCPClient(t *testing.T, endpoint string) *mcp.ClientSession {
	t.Helper()
	return connectMCPClientWithHTTPClient(t, endpoint, &http.Client{Transport: bearerRoundTripper{token: testAPIKey}})
}

func connectMCPClientWithHTTPClient(t *testing.T, endpoint string, httpClient *http.Client) *mcp.ClientSession {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)

	client := mcp.NewClient(&mcp.Implementation{Name: "sandboxd-router-test", Version: "0"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint:             endpoint,
		HTTPClient:           httpClient,
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("initialize over POST %s: %v", mcpserver.Endpoint, err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// postMCPInitialize sends a raw MCP initialize request, optionally with an
// Authorization header, and returns the HTTP status code.
func postMCPInitialize(t *testing.T, url, authorize string) int {
	t.Helper()

	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if authorize != "" {
		req.Header.Set("Authorization", authorize)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func listToolNames(t *testing.T, session *mcp.ClientSession) map[string]bool {
	t.Helper()

	result, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	names := make(map[string]bool, len(result.Tools))
	for _, tool := range result.Tools {
		names[tool.Name] = true
	}
	return names
}

func TestMCPRouteRequiresBearer(t *testing.T) {
	handler, mcpServer, err := newRouterWithGroups(testConfig(), []mcpserver.GroupSpec{}, nil)
	if err != nil {
		t.Fatalf("newRouterWithGroups() error = %v", err)
	}
	t.Cleanup(func() { _ = mcpServer.Shutdown(context.Background()) })

	httpServer := httptest.NewServer(handler)
	t.Cleanup(httpServer.Close)

	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`
	req, err := http.NewRequest(http.MethodPost, httpServer.URL+mcpserver.Endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", mcpserver.Endpoint, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST %s status = %d, want 401", mcpserver.Endpoint, resp.StatusCode)
	}
}

func TestMCPQueryKeyAuth(t *testing.T) {
	// Default config disables query-string API keys on /mcp.
	defaultHandler, defaultMCP, err := newRouterWithGroups(testConfig(), []mcpserver.GroupSpec{}, nil)
	if err != nil {
		t.Fatalf("newRouterWithGroups() error = %v", err)
	}
	t.Cleanup(func() { _ = defaultMCP.Shutdown(context.Background()) })
	defaultServer := httptest.NewServer(defaultHandler)
	t.Cleanup(defaultServer.Close)
	if got := postMCPInitialize(t, defaultServer.URL+mcpserver.Endpoint+"?api_key="+testAPIKey, ""); got != http.StatusUnauthorized {
		t.Fatalf("POST %s?api_key=<valid> with AllowQueryKey=false status = %d, want 401", mcpserver.Endpoint, got)
	}

	// Opt-in AllowQueryKey=true enables ?api_key= on /mcp.
	cfg := testConfig()
	cfg.Auth.AllowQueryKey = true
	handler, mcpServer, err := newRouterWithGroups(cfg, []mcpserver.GroupSpec{}, nil)
	if err != nil {
		t.Fatalf("newRouterWithGroups() error = %v", err)
	}
	t.Cleanup(func() { _ = mcpServer.Shutdown(context.Background()) })

	httpServer := httptest.NewServer(handler)
	t.Cleanup(httpServer.Close)

	// Real MCP handshake over POST /mcp?api_key=<valid> with no Authorization
	// header: initialize succeeds and tools/list works on the session.
	client := &http.Client{Transport: queryKeyRoundTripper{key: testAPIKey}}
	session := connectMCPClientWithHTTPClient(t, httpServer.URL+mcpserver.Endpoint, client)
	_ = listToolNames(t, session)

	tests := []struct {
		name       string
		query      string
		authorize  string
		wantStatus int
	}{
		{name: "wrong query key", query: "?api_key=wrong", wantStatus: http.StatusUnauthorized},
		{name: "empty query key", query: "?api_key=", wantStatus: http.StatusUnauthorized},
		{name: "no credentials", wantStatus: http.StatusUnauthorized},
		{name: "invalid header beats valid query", query: "?api_key=" + testAPIKey, authorize: "Bearer wrong", wantStatus: http.StatusUnauthorized},
		{name: "valid header beats invalid query", query: "?api_key=wrong", authorize: "Bearer " + testAPIKey, wantStatus: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := postMCPInitialize(t, httpServer.URL+mcpserver.Endpoint+tt.query, tt.authorize)
			if got != tt.wantStatus {
				t.Fatalf("POST %s status = %d, want %d", mcpserver.Endpoint+tt.query, got, tt.wantStatus)
			}
		})
	}
}

func TestMCPRejectsSessionCookieAndCrossOrigin(t *testing.T) {
	handler, mcpServer, err := newRouterWithGroups(testConfig(), []mcpserver.GroupSpec{}, nil)
	if err != nil {
		t.Fatalf("newRouterWithGroups() error = %v", err)
	}
	t.Cleanup(func() { _ = mcpServer.Shutdown(context.Background()) })

	httpServer := httptest.NewServer(handler)
	t.Cleanup(httpServer.Close)

	// Mint a browser session cookie via /api/v1/auth/login.
	loginReq, err := http.NewRequest(http.MethodPost, httpServer.URL+"/api/v1/auth/login", strings.NewReader(`{"api_key":"`+testAPIKey+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	loginResp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK || len(loginResp.Cookies()) != 1 {
		t.Fatalf("login failed: %d cookies=%v", loginResp.StatusCode, loginResp.Cookies())
	}
	cookie := loginResp.Cookies()[0]

	// Browser session cookie must not authenticate /mcp.
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`
	req, err := http.NewRequest(http.MethodPost, httpServer.URL+mcpserver.Endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST /mcp with session cookie status = %d, want 401", resp.StatusCode)
	}

	// Cross-origin POST /mcp must be rejected with 403.
	csrfReq, err := http.NewRequest(http.MethodPost, httpServer.URL+mcpserver.Endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	csrfReq.Header.Set("Content-Type", "application/json")
	csrfReq.Header.Set("Accept", "application/json, text/event-stream")
	csrfReq.Header.Set("Authorization", "Bearer "+testAPIKey)
	csrfReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfResp, err := http.DefaultClient.Do(csrfReq)
	if err != nil {
		t.Fatal(err)
	}
	csrfResp.Body.Close()
	if csrfResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin POST /mcp status = %d, want 403", csrfResp.StatusCode)
	}
}

func TestMCPConfigFlagControlsGroupRegistration(t *testing.T) {
	tests := []struct {
		name    string
		enabled bool
		want    bool
	}{
		{name: "code group disabled", enabled: false, want: false},
		{name: "code group enabled", enabled: true, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.Tools.Code.Enabled = tt.enabled

			group := &stubToolGroup{name: "code", toolName: "code_run"}
			handler, mcpServer, err := newRouterWithGroups(cfg, []mcpserver.GroupSpec{{
				Group:   group,
				Enabled: cfg.Tools.Code.Enabled,
			}}, nil)
			if err != nil {
				t.Fatalf("newRouterWithGroups() error = %v", err)
			}
			t.Cleanup(func() { _ = mcpServer.Shutdown(context.Background()) })

			httpServer := httptest.NewServer(handler)
			t.Cleanup(httpServer.Close)

			session := connectMCPClient(t, httpServer.URL+mcpserver.Endpoint)
			names := listToolNames(t, session)
			if got := names["code_run"]; got != tt.want {
				t.Fatalf("tools/list contains code_run = %v, want %v (tools: %v)", got, tt.want, names)
			}

			if tt.want {
				result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "code_run"})
				if err != nil {
					t.Fatalf("tools/call code_run: %v", err)
				}
				if len(result.Content) != 1 {
					t.Fatalf("tools/call code_run content = %v, want one item", result.Content)
				}
				text, ok := result.Content[0].(*mcp.TextContent)
				if !ok || text.Text != "code_run ok" {
					t.Errorf("tools/call code_run result = %#v, want text %q", result.Content[0], "code_run ok")
				}
			}

			wantRegisterCalls := 0
			if tt.want {
				wantRegisterCalls = 1
			}
			if group.registerCalls != wantRegisterCalls {
				t.Errorf("group Register calls = %d, want %d", group.registerCalls, wantRegisterCalls)
			}
		})
	}
}

func TestMCPCodeEnvToggleRemovesCodeRun(t *testing.T) {
	lookup := func(name string) (string, bool) {
		switch name {
		case config.EnvAPIKey:
			return testAPIKey, true
		case config.EnvToolsCodeEnabled:
			return "false", true
		default:
			return "", false
		}
	}
	cfg, err := config.LoadWithEnv("", lookup)
	if err != nil {
		t.Fatalf("LoadWithEnv() error = %v", err)
	}
	if cfg.Tools.Code.Enabled {
		t.Fatal("cfg.Tools.Code.Enabled = true after SANDBOX_TOOLS_CODE_ENABLED=false")
	}

	group := &stubToolGroup{name: "code", toolName: "code_run"}
	handler, mcpServer, err := newRouterWithGroups(cfg, []mcpserver.GroupSpec{{
		Group:   group,
		Enabled: cfg.Tools.Code.Enabled,
	}}, nil)
	if err != nil {
		t.Fatalf("newRouterWithGroups() error = %v", err)
	}
	t.Cleanup(func() { _ = mcpServer.Shutdown(context.Background()) })

	httpServer := httptest.NewServer(handler)
	t.Cleanup(httpServer.Close)

	session := connectMCPClient(t, httpServer.URL+mcpserver.Endpoint)
	if names := listToolNames(t, session); names["code_run"] {
		t.Fatalf("tools/list = %v, want code_run removed by SANDBOX_TOOLS_CODE_ENABLED=false", names)
	}
	if group.registerCalls != 0 {
		t.Errorf("group Register calls = %d, want 0", group.registerCalls)
	}
}

func TestConfiguredToolGroupsIncludesFilesWhenEnabled(t *testing.T) {
	cfg := config.Default()
	cfg.Server.WorkspaceDir = t.TempDir()
	// Keep this test focused on the files group now that shell and code are
	// also wired into configuredToolGroups.
	cfg.Tools.Shell.Enabled = false
	cfg.Tools.Code.Enabled = false

	groups := configuredToolGroups(cfg, nil)
	if len(groups) != 1 {
		t.Fatalf("configuredToolGroups() = %d groups, want 1 (files)", len(groups))
	}
	if got := groups[0].Group.Name(); got != "files" {
		t.Fatalf("configuredToolGroups()[0].Name() = %q, want %q", got, "files")
	}
	if !groups[0].Enabled {
		t.Fatal("configuredToolGroups()[0].Enabled = false, want true")
	}

	cfg.Tools.Files.Enabled = false
	if groups := configuredToolGroups(cfg, nil); len(groups) != 0 {
		t.Fatalf("configuredToolGroups() = %d groups with files disabled, want 0", len(groups))
	}
}

func TestMCPFilesEnvToggleRemovesFilesTools(t *testing.T) {
	allFilesTools := []string{"read", "glob", "grep", "edit", "write", "patch", "delete"}

	tests := []struct {
		name    string
		enabled bool
		want    bool
	}{
		{name: "files group disabled", enabled: false, want: false},
		{name: "files group enabled", enabled: true, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookup := func(name string) (string, bool) {
				switch name {
				case config.EnvAPIKey:
					return testAPIKey, true
				case config.EnvToolsFilesEnabled:
					if tt.enabled {
						return "true", true
					}
					return "false", true
				default:
					return "", false
				}
			}
			cfg, err := config.LoadWithEnv("", lookup)
			if err != nil {
				t.Fatalf("LoadWithEnv() error = %v", err)
			}
			cfg.Server.WorkspaceDir = t.TempDir()

			handler, mcpServer, err := newRouterWithGroups(cfg, configuredToolGroups(cfg, nil), nil)
			if err != nil {
				t.Fatalf("newRouterWithGroups() error = %v", err)
			}
			t.Cleanup(func() { _ = mcpServer.Shutdown(context.Background()) })

			httpServer := httptest.NewServer(handler)
			t.Cleanup(httpServer.Close)

			session := connectMCPClient(t, httpServer.URL+mcpserver.Endpoint)
			names := listToolNames(t, session)
			for _, tool := range allFilesTools {
				if got := names[tool]; got != tt.want {
					t.Errorf("tools/list contains %q = %v, want %v (tools: %v)", tool, got, tt.want, names)
				}
			}
		})
	}
}

func TestMCPEnvTogglesRemoveShellTools(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "shell group disabled"
		if enabled {
			name = "shell group enabled"
		}
		t.Run(name, func(t *testing.T) {
			lookup := func(key string) (string, bool) {
				switch key {
				case config.EnvAPIKey:
					return testAPIKey, true
				case config.EnvToolsShellEnabled:
					if enabled {
						return "true", true
					}
					return "false", true
				default:
					return "", false
				}
			}
			cfg, err := config.LoadWithEnv("", lookup)
			if err != nil {
				t.Fatalf("LoadWithEnv() error = %v", err)
			}
			cfg.Server.WorkspaceDir = t.TempDir()
			cfg.Server.LogDir = t.TempDir()
			cfg.Tools.Code.Enabled = false

			handler, mcpServer, err := newRouterWithGroups(cfg, configuredToolGroups(cfg, nil), nil)
			if err != nil {
				t.Fatalf("newRouterWithGroups() error = %v", err)
			}
			t.Cleanup(func() { _ = mcpServer.Shutdown(context.Background()) })

			httpServer := httptest.NewServer(handler)
			t.Cleanup(httpServer.Close)

			session := connectMCPClient(t, httpServer.URL+mcpserver.Endpoint)
			names := listToolNames(t, session)
			for _, tool := range []string{"shell", "shell_output", "shell_kill"} {
				if got := names[tool]; got != enabled {
					t.Errorf("tools/list contains %q = %v, want %v (tools: %v)", tool, got, enabled, names)
				}
			}
		})
	}
}

func TestMCPEnvTogglesRemoveCodeRunWithRealGroup(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "code group disabled"
		if enabled {
			name = "code group enabled"
		}
		t.Run(name, func(t *testing.T) {
			lookup := func(key string) (string, bool) {
				switch key {
				case config.EnvAPIKey:
					return testAPIKey, true
				case config.EnvToolsCodeEnabled:
					if enabled {
						return "true", true
					}
					return "false", true
				default:
					return "", false
				}
			}
			cfg, err := config.LoadWithEnv("", lookup)
			if err != nil {
				t.Fatalf("LoadWithEnv() error = %v", err)
			}
			cfg.Server.WorkspaceDir = t.TempDir()
			cfg.Server.LogDir = t.TempDir()
			cfg.Tools.Shell.Enabled = false

			handler, mcpServer, err := newRouterWithGroups(cfg, configuredToolGroups(cfg, nil), nil)
			if err != nil {
				t.Fatalf("newRouterWithGroups() error = %v", err)
			}
			t.Cleanup(func() { _ = mcpServer.Shutdown(context.Background()) })

			httpServer := httptest.NewServer(handler)
			t.Cleanup(httpServer.Close)

			session := connectMCPClient(t, httpServer.URL+mcpserver.Endpoint)
			if got := listToolNames(t, session)["code_run"]; got != enabled {
				t.Fatalf("tools/list contains code_run = %v, want %v", got, enabled)
			}
		})
	}
}
