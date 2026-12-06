package code

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func newTestCodeGroup(t *testing.T, configure ...func(*Options)) (*Group, string) {
	t.Helper()
	workspace := t.TempDir()
	opts := Options{
		WorkspaceDir:   workspace,
		DefaultTimeout: 30 * time.Second,
		Runtimes:       []string{"python3", "node", "go", "rust", "bash"},
	}
	for _, fn := range configure {
		fn(&opts)
	}
	return NewGroup(opts), workspace
}

func codeResultText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if result == nil {
		t.Fatal("result is nil")
	}
	var b strings.Builder
	for _, content := range result.Content {
		text, ok := content.(*mcp.TextContent)
		if !ok {
			t.Fatalf("result content = %T, want *mcp.TextContent", content)
		}
		b.WriteString(text.Text)
	}
	return b.String()
}

func decodeCodeResult(t *testing.T, result *mcp.CallToolResult) runResult {
	t.Helper()
	text := codeResultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected tool error: %s", text)
	}
	var value runResult
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatalf("decode result %q: %v", text, err)
	}
	return value
}

func requireCodeToolError(t *testing.T, result *mcp.CallToolResult, wantSubstrings ...string) {
	t.Helper()
	if result == nil {
		t.Fatal("result is nil")
	}
	if !result.IsError {
		t.Fatalf("result.IsError = false, want true (content: %q)", codeResultText(t, result))
	}
	text := codeResultText(t, result)
	for _, want := range wantSubstrings {
		if !strings.Contains(text, want) {
			t.Errorf("error %q does not contain %q", text, want)
		}
	}
}

func TestCodeRunLanguages(t *testing.T) {
	tests := []struct {
		language string
		code     string
	}{
		{language: "python", code: "print(\"hello\")"},
		{language: "node", code: "console.log(\"hello\")"},
		{language: "bash", code: "echo hello"},
		{language: "go", code: "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"hello\") }"},
		{language: "rust", code: "fn main() { println!(\"hello\"); }"},
	}

	for _, tt := range tests {
		t.Run(tt.language, func(t *testing.T) {
			spec := languages[tt.language]
			if _, err := exec.LookPath(spec.binary); err != nil {
				t.Skipf("runtime %q is not installed on this host: %v", spec.runtime, err)
			}

			group, _ := newTestCodeGroup(t)
			result := decodeCodeResult(t, group.codeRun(context.Background(), codeRunArgs{
				Language: tt.language,
				Code:     tt.code,
			}))
			if result.ExitCode != 0 {
				t.Fatalf("exit_code = %d, want 0 (stdout=%q stderr=%q timed_out=%v)", result.ExitCode, result.Stdout, result.Stderr, result.TimedOut)
			}
			if !strings.Contains(result.Stdout, "hello") {
				t.Errorf("stdout = %q, want to contain %q (stderr=%q)", result.Stdout, "hello", result.Stderr)
			}
			if result.DurationMs < 0 {
				t.Errorf("duration_ms = %d, want >= 0", result.DurationMs)
			}
		})
	}
}

func TestCodeRunSeparatesStdoutAndStderr(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skipf("python3 is not installed: %v", err)
	}
	group, _ := newTestCodeGroup(t)

	result := decodeCodeResult(t, group.codeRun(context.Background(), codeRunArgs{
		Language: "python",
		Code:     "import sys\nprint(\"out\")\nprint(\"err\", file=sys.stderr)\nsys.exit(7)\n",
	}))
	if result.ExitCode != 7 {
		t.Errorf("exit_code = %d, want 7", result.ExitCode)
	}
	if normalizeCRLF(result.Stdout) != "out\n" {
		t.Errorf("stdout = %q, want %q", result.Stdout, "out\n")
	}
	if normalizeCRLF(result.Stderr) != "err\n" {
		t.Errorf("stderr = %q, want %q", result.Stderr, "err\n")
	}
}

func TestCodeRunRejectsDisabledAndUnknownLanguages(t *testing.T) {
	group, _ := newTestCodeGroup(t, func(opts *Options) {
		opts.Runtimes = []string{"python3"}
	})

	requireCodeToolError(t, group.codeRun(context.Background(), codeRunArgs{
		Language: "node",
		Code:     "console.log(1)",
	}), "disabled", "node")

	requireCodeToolError(t, group.codeRun(context.Background(), codeRunArgs{
		Language: "ruby",
		Code:     "puts 1",
	}), "unknown language", "ruby")

	requireCodeToolError(t, group.codeRun(context.Background(), codeRunArgs{
		Language: "python",
		Code:     "",
	}), "code is required")

	requireCodeToolError(t, group.codeRun(context.Background(), codeRunArgs{
		Language: "python",
		Code:     "print(1)",
		Workdir:  "does-not-exist",
	}), "does not exist")
}

func TestCodeRunTimeout(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skipf("python3 is not installed: %v", err)
	}
	group, _ := newTestCodeGroup(t)

	started := time.Now()
	result := decodeCodeResult(t, group.codeRun(context.Background(), codeRunArgs{
		Language: "python",
		Code:     "import time\ntime.sleep(30)\n",
		Timeout:  500,
	}))
	elapsed := time.Since(started)

	if !result.TimedOut {
		t.Errorf("timed_out = false, want true (exit_code=%d)", result.ExitCode)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("timed-out snippet took %s, want a prompt timeout", elapsed)
	}
	if result.ExitCode == 0 {
		t.Errorf("exit_code = 0, want non-zero for a killed snippet")
	}
}

func TestCodeRunWorkdir(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skipf("python3 is not installed: %v", err)
	}
	group, workspace := newTestCodeGroup(t)

	sub := filepath.Join(workspace, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	result := decodeCodeResult(t, group.codeRun(context.Background(), codeRunArgs{
		Language: "python",
		Code:     "open(\"made.txt\", \"w\").write(\"data\")",
		Workdir:  "sub",
	}))
	if result.ExitCode != 0 {
		t.Fatalf("exit_code = %d, want 0 (stderr=%q)", result.ExitCode, result.Stderr)
	}
	data, err := os.ReadFile(filepath.Join(sub, "made.txt"))
	if err != nil {
		t.Fatalf("read file created in workdir: %v", err)
	}
	if string(data) != "data" {
		t.Errorf("made.txt = %q, want %q", string(data), "data")
	}
}

func TestCodeRunRustCompileError(t *testing.T) {
	if _, err := exec.LookPath("rustc"); err != nil {
		t.Skipf("rustc is not installed: %v", err)
	}
	group, _ := newTestCodeGroup(t)

	result := decodeCodeResult(t, group.codeRun(context.Background(), codeRunArgs{
		Language: "rust",
		Code:     "fn main() { this is not rust }",
	}))
	if result.ExitCode == 0 {
		t.Error("exit_code = 0, want compile failure")
	}
	if !strings.Contains(result.Stderr, "error") {
		t.Errorf("stderr = %q, want a rustc error", result.Stderr)
	}
}

func TestGroupRegistersCodeRun(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skipf("python3 is not installed: %v", err)
	}
	group, _ := newTestCodeGroup(t)
	server := mcp.NewServer(&mcp.Implementation{Name: "code-test", Version: "0"}, nil)
	if err := group.Register(server); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if got := group.Name(); got != GroupName {
		t.Fatalf("Name() = %q, want %q", got, GroupName)
	}
	if err := group.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "code-test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	found := false
	for _, tool := range listed.Tools {
		if tool.Name == "code_run" {
			found = true
		}
	}
	if !found {
		t.Fatalf("tools/list missing code_run (got %v)", listed.Tools)
	}

	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "code_run",
		Arguments: map[string]any{"language": "python", "code": "print('mcp-call')"},
	})
	if err != nil {
		t.Fatalf("tools/call code_run: %v", err)
	}
	decoded := decodeCodeResult(t, result)
	if decoded.ExitCode != 0 || !strings.Contains(decoded.Stdout, "mcp-call") {
		t.Errorf("code_run call = %+v, want exit 0 containing mcp-call", decoded)
	}
}

func normalizeCRLF(value string) string {
	return strings.ReplaceAll(value, "\r\n", "\n")
}

func TestRuntimeEnabledAcceptsRustcAlias(t *testing.T) {
	group := NewGroup(Options{Runtimes: []string{"rustc"}})
	if !group.runtimeEnabled(languages["rust"]) {
		t.Error("rust disabled when runtimes lists rustc, want enabled")
	}
	if group.runtimeEnabled(languages["bash"]) {
		t.Error("bash enabled when runtimes only lists rustc")
	}
}
