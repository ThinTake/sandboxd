package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ThinTake/sandboxd/internal/agentenv"
)

// TestShellPathSettingsReachAgentShell is the end-to-end path for the web
// UI PATH setting: PUT /api/v1/settings/shell-path updates the shared
// store, and the agent's MCP shell tool (bash -c, which never reads
// .bashrc) then finds a binary that only exists in that directory.
func TestShellPathSettingsReachAgentShell(t *testing.T) {
	bashPath := testBashPath(t)

	binDir := t.TempDir()
	scriptPath := filepath.Join(binDir, "sandboxd-path-test-cmd")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\necho path-test-ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := testConfig()
	cfg.Server.WorkspaceDir = t.TempDir()
	cfg.Server.LogDir = t.TempDir()
	cfg.Tools.Shell.ShellBin = bashPath
	cfg.Tools.Files.Enabled = false
	cfg.Tools.Code.Enabled = false

	envStore, err := agentenv.NewStore(nil, filepath.Join(t.TempDir(), "agent-path.json"))
	if err != nil {
		t.Fatal(err)
	}
	state, err := newRouterWithState(cfg, configuredToolGroups(cfg, envStore), envStore)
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

	// Before the PUT, the binary is not reachable.
	assertShellCommand(t, server, "sandboxd-path-test-cmd", false)

	// Save the directory through the same API the web UI uses.
	reqBody, _ := json.Marshal(map[string]any{"extra_path_dirs": []string{binDir}})
	req, err := http.NewRequest(http.MethodPut, server.URL+"/api/v1/settings/shell-path", strings.NewReader(string(reqBody)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT shell-path: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT shell-path status = %d: %s", resp.StatusCode, body)
	}

	// Now the agent shell finds and runs it. No restart, no .bashrc.
	assertShellCommand(t, server, "sandboxd-path-test-cmd", true)
}

func assertShellCommand(t *testing.T, server *httptest.Server, command string, wantFound bool) {
	t.Helper()
	session := connectMCPClient(t, server.URL+"/mcp")
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "shell",
		Arguments: map[string]any{"command": command},
	})
	if err != nil {
		t.Fatalf("tools/call shell %q: %v", command, err)
	}
	var text strings.Builder
	for _, content := range result.Content {
		if tc, ok := content.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	found := strings.Contains(text.String(), "path-test-ok")
	if found != wantFound {
		t.Fatalf("shell %q found=%v, want %v (result: %s)", command, found, wantFound, text.String())
	}
}

func testBashPath(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		for _, candidate := range []string{
			`C:\Program Files\Git\bin\bash.exe`,
			`C:\Program Files\Git\usr\bin\bash.exe`,
		} {
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
	} else if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	if bashPath, err := exec.LookPath("bash"); err == nil {
		return bashPath
	}
	t.Skip("bash is not available on this host")
	return ""
}
