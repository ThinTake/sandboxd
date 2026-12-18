package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ThinTake/sandboxd/internal/agentenv"
)

func newTestShellGroup(t *testing.T, configure ...func(*Options)) (*Group, string) {
	t.Helper()

	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash is not available on this host: %v", err)
	}

	workspace := t.TempDir()
	opts := Options{
		WorkspaceDir:   workspace,
		LogDir:         t.TempDir(),
		ShellBin:       bashPath,
		DefaultTimeout: 15 * time.Second,
		MaxOutputBytes: DefaultMaxOutputBytes,
	}
	for _, fn := range configure {
		fn(&opts)
	}
	group := NewGroup(opts)
	t.Cleanup(func() { _ = group.Shutdown(context.Background()) })
	return group, workspace
}

func requireShellPython(t *testing.T, group *Group) {
	t.Helper()
	cmd := exec.Command(group.shellBin, "-c", "command -v python3")
	if err := cmd.Run(); err != nil {
		t.Skipf("python3 is not available inside %s: %v", group.shellBin, err)
	}
}

func resultText(t *testing.T, result *mcp.CallToolResult) string {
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

func decodeResult[T any](t *testing.T, result *mcp.CallToolResult) T {
	t.Helper()
	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected tool error: %s", text)
	}
	var value T
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatalf("decode result %q: %v", text, err)
	}
	return value
}

func requireToolError(t *testing.T, result *mcp.CallToolResult, wantSubstrings ...string) {
	t.Helper()
	if result == nil {
		t.Fatal("result is nil")
	}
	if !result.IsError {
		t.Fatalf("result.IsError = false, want true (content: %q)", resultText(t, result))
	}
	text := resultText(t, result)
	for _, want := range wantSubstrings {
		if !strings.Contains(text, want) {
			t.Errorf("error %q does not contain %q", text, want)
		}
	}
}

func TestShellForeground(t *testing.T) {
	group, _ := newTestShellGroup(t)

	result := decodeResult[foregroundResult](t, group.shell(context.Background(), shellArgs{
		Command: "echo out; echo err >&2; exit 3",
	}))

	if result.ExitCode != 3 {
		t.Errorf("exit_code = %d, want 3", result.ExitCode)
	}
	if result.TimedOut {
		t.Error("timed_out = true, want false")
	}
	if !strings.Contains(result.StdoutStderr, "out") || !strings.Contains(result.StdoutStderr, "err") {
		t.Errorf("stdout_stderr = %q, want combined stdout and stderr", result.StdoutStderr)
	}
	if result.DurationMs < 0 {
		t.Errorf("duration_ms = %d, want >= 0", result.DurationMs)
	}
	if result.LogPath == "" {
		t.Fatal("log_path is empty")
	}
	logged, err := os.ReadFile(result.LogPath)
	if err != nil {
		t.Fatalf("read log %q: %v", result.LogPath, err)
	}
	if string(logged) != result.StdoutStderr {
		t.Errorf("log = %q, want inline output %q", string(logged), result.StdoutStderr)
	}
}

func TestShellExtraPathDirsReachCommands(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "sandboxd-path-test-cmd")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\necho path-test-ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	store, err := agentenv.NewStore([]string{dir}, "")
	if err != nil {
		t.Fatal(err)
	}
	group, _ := newTestShellGroup(t, func(opts *Options) {
		opts.PathStore = store
	})

	// Foreground: the binary only exists in the extra PATH directory.
	result := decodeResult[foregroundResult](t, group.shell(context.Background(), shellArgs{
		Command: "sandboxd-path-test-cmd",
	}))
	if result.ExitCode != 0 || !strings.Contains(result.StdoutStderr, "path-test-ok") {
		t.Fatalf("foreground with extra PATH dir: exit=%d output=%q, want exit 0 with path-test-ok", result.ExitCode, result.StdoutStderr)
	}

	// Background jobs get the same environment.
	job := decodeResult[backgroundResult](t, group.shell(context.Background(), shellArgs{
		Command:    `sandboxd-path-test-cmd`,
		Background: true,
	}))
	waitForTestJobExit(t, group, job.JobID, 10*time.Second)
	output := decodeResult[outputResult](t, group.shellOutput(context.Background(), shellOutputArgs{JobID: job.JobID}))
	if !strings.Contains(output.Output, "path-test-ok") {
		t.Fatalf("background output = %q, want path-test-ok", output.Output)
	}

	// Updates are read live: clearing the store removes the directory.
	if _, err := store.Set(nil); err != nil {
		t.Fatal(err)
	}
	result = decodeResult[foregroundResult](t, group.shell(context.Background(), shellArgs{
		Command: "sandboxd-path-test-cmd",
	}))
	if result.ExitCode == 0 || strings.Contains(result.StdoutStderr, "path-test-ok") {
		t.Fatalf("after clearing extra PATH dirs: exit=%d output=%q, want failure without path-test-ok", result.ExitCode, result.StdoutStderr)
	}
}

func TestShellForegroundWorkdir(t *testing.T) {
	group, workspace := newTestShellGroup(t)

	sub := filepath.Join(workspace, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	result := decodeResult[foregroundResult](t, group.shell(context.Background(), shellArgs{
		Command: "printf data > made.txt",
		Workdir: "sub",
	}))
	if result.ExitCode != 0 {
		t.Fatalf("exit_code = %d, want 0 (%s)", result.ExitCode, result.StdoutStderr)
	}
	data, err := os.ReadFile(filepath.Join(sub, "made.txt"))
	if err != nil {
		t.Fatalf("read file created in workdir: %v", err)
	}
	if string(data) != "data" {
		t.Errorf("made.txt = %q, want %q", string(data), "data")
	}
}

func TestShellForegroundTimeoutKillsProcessTree(t *testing.T) {
	group, workspace := newTestShellGroup(t)
	requireShellPython(t, group)

	// The parent spawns a child that would create marker.txt after two seconds,
	// then sleeps far past the tool timeout. Killing the process group must
	// prevent the marker from ever appearing.
	command := `python3 - <<'PY'
import pathlib, subprocess, sys, time
subprocess.Popen([sys.executable, '-c', 'import pathlib, time; time.sleep(2); pathlib.Path("marker.txt").write_text("survived")'])
time.sleep(60)
PY`

	started := time.Now()
	result := decodeResult[foregroundResult](t, group.shell(context.Background(), shellArgs{
		Command: command,
		Timeout: 750,
	}))
	elapsed := time.Since(started)

	if !result.TimedOut {
		t.Errorf("timed_out = false, want true (exit_code=%d, output=%q)", result.ExitCode, result.StdoutStderr)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("timed-out command took %s, want the process tree killed promptly", elapsed)
	}

	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(workspace, "marker.txt")); err == nil {
		t.Fatal("child process survived the timeout and wrote marker.txt")
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat marker: %v", err)
	}
}

func TestShellOutputTruncatesInlineAndKeepsFullLog(t *testing.T) {
	group, _ := newTestShellGroup(t)
	requireShellPython(t, group)

	const outputBytes = 60000
	result := decodeResult[foregroundResult](t, group.shell(context.Background(), shellArgs{
		Command: fmt.Sprintf(`python3 -c 'print("x"*%d)'`, outputBytes),
	}))

	if !result.Truncated {
		t.Error("truncated = false, want true")
	}
	note := "[Output truncated. Full log saved at: " + result.LogPath + "]"
	if !strings.Contains(result.StdoutStderr, note) {
		t.Errorf("inline output missing truncation note %q", note)
	}
	if len(result.StdoutStderr) > DefaultMaxOutputBytes+len(note)+2 {
		t.Errorf("inline output has %d bytes, want about %d", len(result.StdoutStderr), DefaultMaxOutputBytes+len(note))
	}
	if strings.Count(result.StdoutStderr, "x") != DefaultMaxOutputBytes {
		t.Errorf("inline output has %d x bytes, want %d", strings.Count(result.StdoutStderr, "x"), DefaultMaxOutputBytes)
	}

	logged, err := os.ReadFile(result.LogPath)
	if err != nil {
		t.Fatalf("read full log %q: %v", result.LogPath, err)
	}
	if len(logged) < outputBytes {
		t.Errorf("full log has %d bytes, want at least %d", len(logged), outputBytes)
	}
	if strings.Count(string(logged), "x") < outputBytes {
		t.Errorf("full log is missing output bytes: %d x characters", strings.Count(string(logged), "x"))
	}
}

type backgroundResult struct {
	JobID   string `json:"job_id"`
	PID     int    `json:"pid"`
	LogPath string `json:"log_path"`
	Status  string `json:"status"`
}

func TestShellBackgroundInspectAndKill(t *testing.T) {
	// A deliberately short default timeout proves background jobs do not
	// inherit the foreground timeout.
	group, _ := newTestShellGroup(t, func(opts *Options) {
		opts.DefaultTimeout = 500 * time.Millisecond
	})
	requireShellPython(t, group)

	port := freePort(t)
	job := decodeResult[backgroundResult](t, group.shell(context.Background(), shellArgs{
		Command:    fmt.Sprintf("python3 -u -m http.server %d --bind 0.0.0.0", port),
		Background: true,
	}))
	if job.Status != "running" {
		t.Errorf("status = %q, want running", job.Status)
	}
	if job.JobID == "" || job.PID <= 0 || job.LogPath == "" {
		t.Fatalf("background result = %+v, want job_id, pid, and log_path", job)
	}

	// Wait past the foreground default timeout: the background job must live on.
	time.Sleep(1200 * time.Millisecond)
	if output := decodeResult[outputResult](t, group.shellOutput(context.Background(), shellOutputArgs{JobID: job.JobID})); output.Status != "running" {
		t.Fatalf("background job status after default foreground timeout = %q, want running (output: %q)", output.Status, output.Output)
	}

	waitForPort(t, port, true, 20*time.Second)
	output := waitForLogContains(t, group, job.JobID, "Serving HTTP", 10*time.Second)
	if output.Status != "running" {
		t.Fatalf("server job status = %q, want running (output: %q)", output.Status, output.Output)
	}

	kill := decodeResult[killResult](t, group.shellKill(context.Background(), shellKillArgs{JobID: job.JobID, Signal: "KILL"}))
	if kill.Signal != "KILL" {
		t.Errorf("kill signal = %q, want KILL", kill.Signal)
	}

	exitDeadline := time.Now().Add(15 * time.Second)
	for {
		output = decodeResult[outputResult](t, group.shellOutput(context.Background(), shellOutputArgs{JobID: job.JobID}))
		if output.Status == "exited" {
			break
		}
		if time.Now().After(exitDeadline) {
			t.Fatalf("job %s still %s after shell_kill", job.JobID, output.Status)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if output.ExitCode == nil {
		t.Error("exited job is missing exit_code")
	}
	waitForPort(t, port, false, 15*time.Second)
}

func TestShellOutputPagination(t *testing.T) {
	group, _ := newTestShellGroup(t)

	job := decodeResult[backgroundResult](t, group.shell(context.Background(), shellArgs{
		Command:    "printf abcdef",
		Background: true,
	}))
	waitForTestJobExit(t, group, job.JobID, 10*time.Second)

	first := decodeResult[outputResult](t, group.shellOutput(context.Background(), shellOutputArgs{
		JobID: job.JobID,
		Limit: 3,
	}))
	if first.Output != "abc" {
		t.Errorf("first page = %q, want %q", first.Output, "abc")
	}
	if first.NextOffset == nil || *first.NextOffset != 3 {
		t.Errorf("first next_offset = %v, want 3", first.NextOffset)
	}

	second := decodeResult[outputResult](t, group.shellOutput(context.Background(), shellOutputArgs{
		JobID:  job.JobID,
		Offset: 3,
		Limit:  3,
	}))
	if second.Output != "def" {
		t.Errorf("second page = %q, want %q", second.Output, "def")
	}
	if second.NextOffset != nil {
		t.Errorf("second next_offset = %v, want nil", *second.NextOffset)
	}
	if second.Status != "exited" || second.ExitCode == nil || *second.ExitCode != 0 {
		t.Errorf("second page status/exit = %q/%v, want exited/0", second.Status, second.ExitCode)
	}

	past := decodeResult[outputResult](t, group.shellOutput(context.Background(), shellOutputArgs{
		JobID:  job.JobID,
		Offset: 100,
	}))
	if past.Output != "" {
		t.Errorf("offset past EOF output = %q, want empty", past.Output)
	}
}

func TestShellErrorsAreToolErrors(t *testing.T) {
	group, _ := newTestShellGroup(t)

	requireToolError(t, group.shell(context.Background(), shellArgs{}), "command is required")
	requireToolError(t, group.shell(context.Background(), shellArgs{Command: "echo hi", Workdir: "missing-dir"}), "does not exist")
	requireToolError(t, group.shellOutput(context.Background(), shellOutputArgs{}), "job_id is required")
	requireToolError(t, group.shellOutput(context.Background(), shellOutputArgs{JobID: "nope"}), "unknown job_id")
	requireToolError(t, group.shellKill(context.Background(), shellKillArgs{JobID: "nope"}), "unknown job_id")

	job := decodeResult[backgroundResult](t, group.shell(context.Background(), shellArgs{
		Command:    "sleep 60",
		Background: true,
	}))
	t.Cleanup(func() {
		group.shellKill(context.Background(), shellKillArgs{JobID: job.JobID, Signal: "KILL"})
	})
	requireToolError(t, group.shellKill(context.Background(), shellKillArgs{JobID: job.JobID, Signal: "HUP"}), "invalid signal")
}

func TestShellShutdownKillsBackgroundJobs(t *testing.T) {
	group, _ := newTestShellGroup(t)

	job := decodeResult[backgroundResult](t, group.shell(context.Background(), shellArgs{
		Command:    "sleep 60",
		Background: true,
	}))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := group.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}

	output := decodeResult[outputResult](t, group.shellOutput(context.Background(), shellOutputArgs{JobID: job.JobID}))
	if output.Status != "exited" {
		t.Fatalf("job status after Shutdown = %q, want exited", output.Status)
	}
}

func TestGroupRegistersShellTools(t *testing.T) {
	group, _ := newTestShellGroup(t)
	server := mcp.NewServer(&mcp.Implementation{Name: "shell-test", Version: "0"}, nil)
	if err := group.Register(server); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if got := group.Name(); got != GroupName {
		t.Fatalf("Name() = %q, want %q", got, GroupName)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "shell-test-client", Version: "0"}, nil)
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
	for _, want := range []string{"shell", "shell_output", "shell_kill"} {
		if !names[want] {
			t.Errorf("tools/list missing %q (got %v)", want, names)
		}
	}

	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "shell",
		Arguments: map[string]any{"command": "echo mcp-call"},
	})
	if err != nil {
		t.Fatalf("tools/call shell: %v", err)
	}
	decoded := decodeResult[foregroundResult](t, result)
	if decoded.ExitCode != 0 || !strings.Contains(decoded.StdoutStderr, "mcp-call") {
		t.Errorf("shell call = %+v, want exit 0 containing mcp-call", decoded)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("release port: %v", err)
	}
	return port
}

func waitForPort(t *testing.T, port int, wantOpen bool, timeout time.Duration) {
	t.Helper()
	address := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(timeout)
	for {
		conn, err := net.DialTimeout("tcp", address, 250*time.Millisecond)
		open := err == nil
		if open {
			_ = conn.Close()
		}
		if open == wantOpen {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("port %d open = %v after %s, want %v", port, open, timeout, wantOpen)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func waitForTestJobExit(t *testing.T, group *Group, jobID string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		output := decodeResult[outputResult](t, group.shellOutput(context.Background(), shellOutputArgs{JobID: jobID}))
		if output.Status == "exited" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s still %s after %s", jobID, output.Status, timeout)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func waitForLogContains(t *testing.T, group *Group, jobID, want string, timeout time.Duration) outputResult {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last outputResult
	for {
		last = decodeResult[outputResult](t, group.shellOutput(context.Background(), shellOutputArgs{JobID: jobID, Limit: 4096}))
		if strings.Contains(last.Output, want) {
			return last
		}
		if time.Now().After(deadline) {
			t.Fatalf("log for job %s does not contain %q after %s (output: %q)", jobID, want, timeout, last.Output)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestShellForegroundStripsAPIKeyWithoutPathStore(t *testing.T) {
	t.Setenv("SANDBOX_API_KEY", "secret-foreground-key")
	t.Setenv("SANDBOX_AUTH_API_KEYS", "secret-alias-key")
	group, _ := newTestShellGroup(t)

	result := decodeResult[foregroundResult](t, group.shell(context.Background(), shellArgs{
		Command: `printf '%s|%s' "$SANDBOX_API_KEY" "$SANDBOX_AUTH_API_KEYS"`,
	}))
	if result.StdoutStderr != "|" {
		t.Fatalf("foreground shell leaked API key env: got %q, want %q", result.StdoutStderr, "|")
	}
}
