package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// stubGroup is a test ToolGroup that records lifecycle calls and registers
// trivial no-argument tools.
type stubGroup struct {
	name          string
	tools         []string
	registerErr   error
	shutdownErr   error
	registerCalls int
	shutdownCalls int
}

func (g *stubGroup) Name() string { return g.name }

func (g *stubGroup) Register(s *mcp.Server) error {
	g.registerCalls++
	if g.registerErr != nil {
		return g.registerErr
	}
	for _, name := range g.tools {
		toolName := name
		s.AddTool(&mcp.Tool{
			Name:        toolName,
			Description: "stub tool " + toolName,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: toolName + " ok"}},
			}, nil
		})
	}
	return nil
}

func (g *stubGroup) Shutdown(context.Context) error {
	g.shutdownCalls++
	return g.shutdownErr
}

func newTestSDKServer() *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: "registry-test", Version: "0"}, nil)
}

func newInMemorySession(t *testing.T, s *mcp.Server) *mcp.ClientSession {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	go func() {
		_ = s.Run(ctx, serverTransport)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "registry-test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect MCP client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func listedTools(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()

	result, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	names := make([]string, 0, len(result.Tools))
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestRegistryRegisterAllSkipsDisabledGroups(t *testing.T) {
	enabled := &stubGroup{name: "files", tools: []string{"read"}}
	disabled := &stubGroup{name: "code", tools: []string{"code_run"}}

	registry := NewRegistry()
	if err := registry.Add(enabled, true); err != nil {
		t.Fatalf("Add(enabled) error = %v", err)
	}
	if err := registry.Add(disabled, false); err != nil {
		t.Fatalf("Add(disabled) error = %v", err)
	}

	sdk := newTestSDKServer()
	if err := registry.RegisterAll(sdk); err != nil {
		t.Fatalf("RegisterAll() error = %v", err)
	}

	if enabled.registerCalls != 1 {
		t.Errorf("enabled group Register calls = %d, want 1", enabled.registerCalls)
	}
	if disabled.registerCalls != 0 {
		t.Errorf("disabled group Register calls = %d, want 0", disabled.registerCalls)
	}

	names := listedTools(t, newInMemorySession(t, sdk))
	if len(names) != 1 || names[0] != "read" {
		t.Fatalf("tools/list = %v, want [read]", names)
	}
}

func TestRegistryRegisterAllIsIdempotent(t *testing.T) {
	group := &stubGroup{name: "files", tools: []string{"read"}}
	registry := NewRegistry()
	if err := registry.Add(group, true); err != nil {
		t.Fatalf("Add() error = %v", err)
	}

	sdk := newTestSDKServer()
	if err := registry.RegisterAll(sdk); err != nil {
		t.Fatalf("first RegisterAll() error = %v", err)
	}
	if err := registry.RegisterAll(sdk); err != nil {
		t.Fatalf("second RegisterAll() error = %v", err)
	}

	if group.registerCalls != 1 {
		t.Errorf("Register calls = %d, want 1", group.registerCalls)
	}
	if names := listedTools(t, newInMemorySession(t, sdk)); len(names) != 1 {
		t.Errorf("tools/list = %v, want exactly [read]", names)
	}
}

func TestRegistryShutdownOnlyRegisteredGroupsOnce(t *testing.T) {
	enabled := &stubGroup{name: "files"}
	disabled := &stubGroup{name: "code"}

	registry := NewRegistry()
	if err := registry.Add(enabled, true); err != nil {
		t.Fatalf("Add(enabled) error = %v", err)
	}
	if err := registry.Add(disabled, false); err != nil {
		t.Fatalf("Add(disabled) error = %v", err)
	}
	if err := registry.RegisterAll(newTestSDKServer()); err != nil {
		t.Fatalf("RegisterAll() error = %v", err)
	}

	if err := registry.Shutdown(context.Background()); err != nil {
		t.Fatalf("first Shutdown() error = %v", err)
	}
	if err := registry.Shutdown(context.Background()); err != nil {
		t.Fatalf("second Shutdown() error = %v", err)
	}

	if enabled.shutdownCalls != 1 {
		t.Errorf("enabled group Shutdown calls = %d, want 1", enabled.shutdownCalls)
	}
	if disabled.shutdownCalls != 0 {
		t.Errorf("disabled group Shutdown calls = %d, want 0", disabled.shutdownCalls)
	}
}

func TestRegistryShutdownJoinsErrors(t *testing.T) {
	first := &stubGroup{name: "files", shutdownErr: errors.New("files failed")}
	second := &stubGroup{name: "shell", shutdownErr: errors.New("shell failed")}

	registry := NewRegistry()
	for _, group := range []*stubGroup{first, second} {
		if err := registry.Add(group, true); err != nil {
			t.Fatalf("Add(%q) error = %v", group.name, err)
		}
	}
	if err := registry.RegisterAll(newTestSDKServer()); err != nil {
		t.Fatalf("RegisterAll() error = %v", err)
	}

	err := registry.Shutdown(context.Background())
	if err == nil {
		t.Fatal("Shutdown() error = nil, want joined errors")
	}
	for _, want := range []string{"files failed", "shell failed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Shutdown() error = %v, want it to contain %q", err, want)
		}
	}
}

func TestRegistryAddValidation(t *testing.T) {
	registry := NewRegistry()
	if err := registry.Add(nil, true); err == nil {
		t.Error("Add(nil) error = nil, want error")
	}
	if err := registry.Add(&stubGroup{name: "  "}, true); err == nil {
		t.Error("Add(empty name) error = nil, want error")
	}
	if err := registry.Add(&stubGroup{name: "files"}, true); err != nil {
		t.Fatalf("Add(files) error = %v", err)
	}
	if err := registry.Add(&stubGroup{name: "files"}, true); err == nil {
		t.Error("duplicate Add error = nil, want error")
	}
}

func TestRegistrySetEnabled(t *testing.T) {
	group := &stubGroup{name: "code", tools: []string{"code_run"}}
	registry := NewRegistry()
	if err := registry.Add(group, false); err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if registry.Enabled("code") {
		t.Error("Enabled(code) = true, want false")
	}
	if err := registry.SetEnabled("code", true); err != nil {
		t.Fatalf("SetEnabled(code, true) error = %v", err)
	}
	if !registry.Enabled("code") {
		t.Error("Enabled(code) = false, want true")
	}

	sdk := newTestSDKServer()
	if err := registry.RegisterAll(sdk); err != nil {
		t.Fatalf("RegisterAll() error = %v", err)
	}
	if names := listedTools(t, newInMemorySession(t, sdk)); len(names) != 1 || names[0] != "code_run" {
		t.Fatalf("tools/list = %v, want [code_run]", names)
	}

	if err := registry.SetEnabled("code", false); err == nil {
		t.Error("SetEnabled after registration error = nil, want error")
	}
	if err := registry.SetEnabled("missing", true); err == nil {
		t.Error("SetEnabled(unknown) error = nil, want error")
	}
}

func TestRegistryRegisterErrorStopsRegistration(t *testing.T) {
	first := &stubGroup{name: "files", tools: []string{"read"}}
	broken := &stubGroup{name: "shell", registerErr: errors.New("boom")}
	later := &stubGroup{name: "code", tools: []string{"code_run"}}

	registry := NewRegistry()
	for _, group := range []*stubGroup{first, broken, later} {
		if err := registry.Add(group, true); err != nil {
			t.Fatalf("Add(%q) error = %v", group.name, err)
		}
	}

	err := registry.RegisterAll(newTestSDKServer())
	if err == nil {
		t.Fatal("RegisterAll() error = nil, want error")
	}
	if !strings.Contains(err.Error(), `"shell"`) || !strings.Contains(err.Error(), "boom") {
		t.Errorf("RegisterAll() error = %v, want group name and cause", err)
	}
	if later.registerCalls != 0 {
		t.Errorf("group after failure Register calls = %d, want 0", later.registerCalls)
	}
}

func TestRegistryNamesAndEnabled(t *testing.T) {
	registry := NewRegistry()
	for _, spec := range []GroupSpec{
		{Group: &stubGroup{name: "files"}, Enabled: true},
		{Group: &stubGroup{name: "shell"}, Enabled: false},
	} {
		if err := registry.Add(spec.Group, spec.Enabled); err != nil {
			t.Fatalf("Add(%q) error = %v", spec.Group.Name(), err)
		}
	}

	names := registry.Names()
	if len(names) != 2 || names[0] != "files" || names[1] != "shell" {
		t.Fatalf("Names() = %v, want [files shell]", names)
	}
	if !registry.Enabled("files") {
		t.Error("Enabled(files) = false, want true")
	}
	if registry.Enabled("shell") {
		t.Error("Enabled(shell) = true, want false")
	}
	if registry.Enabled("missing") {
		t.Error("Enabled(missing) = true, want false")
	}
}
