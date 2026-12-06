package files

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestGroupRegistersAndCallsTools(t *testing.T) {
	group, dir := newTestGroup(t, false)
	server := mcp.NewServer(&mcp.Implementation{Name: "files-test", Version: "0"}, nil)
	if err := group.Register(server); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if group.Name() != GroupName {
		t.Fatalf("Name() = %q, want %q", group.Name(), GroupName)
	}
	if err := group.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "files-test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	names := make(map[string]bool)
	for _, tool := range listed.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"read", "glob", "grep", "edit", "write", "patch", "delete"} {
		if !names[want] {
			t.Errorf("tools/list missing %q (got %v)", want, names)
		}
	}

	readResult, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "read", Arguments: map[string]any{"path": "."}})
	if err != nil {
		t.Fatalf("tools/call read: %v", err)
	}
	if readResult.IsError {
		t.Fatalf("tools/call read returned tool error: %s", resultText(t, readResult))
	}

	mustWrite(t, filepath.Join(dir, "call.txt"), "old value\n")
	editResult, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "edit",
		Arguments: map[string]any{
			"path":      "call.txt",
			"oldString": "old",
			"newString": "new",
		},
	})
	if err != nil {
		t.Fatalf("tools/call edit: %v", err)
	}
	if editResult.IsError {
		t.Fatalf("tools/call edit returned tool error: %s", resultText(t, editResult))
	}
	if got := mustRead(t, filepath.Join(dir, "call.txt")); got != "new value\n" {
		t.Fatalf("edited file = %q, want %q", got, "new value\n")
	}

	// caseSensitive must default to true when omitted from JSON arguments.
	mustWrite(t, filepath.Join(dir, "case.txt"), "Foo upper\nfoo lower\n")
	grepResult, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "grep",
		Arguments: map[string]any{"pattern": "foo", "path": "case.txt"},
	})
	if err != nil {
		t.Fatalf("tools/call grep: %v", err)
	}
	if grepResult.IsError {
		t.Fatalf("tools/call grep returned tool error: %s", resultText(t, grepResult))
	}
	grepText := resultText(t, grepResult)
	if !strings.Contains(grepText, "case.txt:2: foo lower") {
		t.Errorf("grep result missing lowercase match: %s", grepText)
	}
	if strings.Contains(grepText, "Foo upper") {
		t.Errorf("grep matched uppercase text despite caseSensitive default: %s", grepText)
	}
}
