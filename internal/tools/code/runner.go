package code

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ThinTake/sandboxd/internal/agentenv"
)

// languageSpec maps the public language enum to the configured runtime name,
// the executable to run, and the snippet file extension. The configured name
// differs from the binary for rust: tools.code.runtimes lists "rust" while the
// compiler is "rustc".
type languageSpec struct {
	runtime   string
	binary    string
	extension string
}

var languages = map[string]languageSpec{
	"python": {runtime: "python3", binary: "python3", extension: ".py"},
	"node":   {runtime: "node", binary: "node", extension: ".js"},
	"go":     {runtime: "go", binary: "go", extension: ".go"},
	"rust":   {runtime: "rust", binary: "rustc", extension: ".rs"},
	"bash":   {runtime: "bash", binary: "bash", extension: ".sh"},
}

var languageOrder = []string{"bash", "go", "node", "python", "rust"}

type codeRunArgs struct {
	Language string `json:"language"`
	Code     string `json:"code"`
	Workdir  string `json:"workdir,omitempty"`
	Timeout  int    `json:"timeout,omitempty"`
}

type runResult struct {
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ExitCode   int    `json:"exit_code"`
	DurationMs int64  `json:"duration_ms"`
	TimedOut   bool   `json:"timed_out"`
}

func (g *Group) codeRun(ctx context.Context, args codeRunArgs) *mcp.CallToolResult {
	language := strings.ToLower(strings.TrimSpace(args.Language))
	if language == "" {
		return errorResult("code_run: language is required (valid languages: %s)", strings.Join(languageOrder, ", "))
	}
	spec, ok := languages[language]
	if !ok {
		return errorResult("code_run: unknown language %q (valid languages: %s)", args.Language, strings.Join(languageOrder, ", "))
	}
	if !g.runtimeEnabled(spec) {
		enabled := "none"
		if len(g.runtimeOrder) > 0 {
			enabled = strings.Join(g.runtimeOrder, ", ")
		}
		return errorResult("code_run: language %q is disabled: runtime %q is not in tools.code.runtimes (enabled: %s)", language, spec.runtime, enabled)
	}
	if strings.TrimSpace(args.Code) == "" {
		return errorResult("code_run: code is required")
	}
	if args.Timeout < 0 {
		return errorResult("code_run: timeout must be zero or a positive number of milliseconds")
	}

	runtimePath, err := agentenv.Lookup(spec.binary, g.pathDirs())
	if err != nil {
		return errorResult("code_run: language %q is unavailable: runtime %q was not found on PATH", language, spec.binary)
	}
	workdir, err := g.resolveWorkdir(args.Workdir)
	if err != nil {
		return errorResult("code_run: %v", err)
	}

	tmpDir, err := os.MkdirTemp("", "sandboxd-code-")
	if err != nil {
		return errorResult("code_run: create temporary directory: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	srcPath := filepath.Join(tmpDir, "main"+spec.extension)
	if err := os.WriteFile(srcPath, []byte(args.Code), 0o600); err != nil {
		return errorResult("code_run: write snippet: %v", err)
	}

	timeout := g.defaultTimeout
	if args.Timeout > 0 {
		timeout = time.Duration(args.Timeout) * time.Millisecond
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	started := time.Now()
	result, err := g.execute(runCtx, language, runtimePath, tmpDir, srcPath, workdir, g.environ())
	result.DurationMs = time.Since(started).Milliseconds()
	result.TimedOut = errors.Is(runCtx.Err(), context.DeadlineExceeded)
	if err != nil {
		return errorResult("code_run: %v", err)
	}

	payload, _ := json.Marshal(result)
	return textResult("%s", payload)
}

// pathDirs returns the configured extra PATH directories, or nil.
func (g *Group) pathDirs() []string {
	if g.pathStore == nil {
		return nil
	}
	return g.pathStore.Dirs()
}

// environ returns the snippet environment: the daemon's environment with
// the extra PATH directories prepended, or nil (inherit) without a store.
func (g *Group) environ() []string {
	if g.pathStore == nil {
		return nil
	}
	return g.pathStore.Environ(os.Environ())
}

func (g *Group) execute(ctx context.Context, language, runtimePath, tmpDir, srcPath, workdir string, env []string) (runResult, error) {
	if language == "rust" {
		return runRust(ctx, runtimePath, tmpDir, srcPath, workdir, env)
	}
	return runScript(ctx, language, runtimePath, srcPath, workdir, env)
}

func runScript(ctx context.Context, language, runtimePath, srcPath, workdir string, env []string) (runResult, error) {
	script := scriptArg(runtimePath, srcPath)
	var cmd *exec.Cmd
	if language == "go" {
		cmd = exec.CommandContext(ctx, runtimePath, "run", script)
	} else {
		cmd = exec.CommandContext(ctx, runtimePath, script)
	}
	cmd.Dir = workdir

	return runCommand(cmd, runtimePath, env)
}

// runRust compiles the snippet with rustc and then runs the produced binary.
func runRust(ctx context.Context, runtimePath, tmpDir, srcPath, workdir string, env []string) (runResult, error) {
	outName := "program"
	if runtime.GOOS == "windows" {
		outName += ".exe"
	}
	outPath := filepath.Join(tmpDir, outName)

	compile := exec.CommandContext(ctx, runtimePath, srcPath, "-o", outPath)
	compile.Dir = workdir
	compileResult, err := runCommand(compile, runtimePath, env)
	if err != nil {
		return compileResult, err
	}
	if compileResult.ExitCode != 0 {
		return compileResult, nil
	}
	if err := ctx.Err(); err != nil {
		return compileResult, nil
	}

	run := exec.CommandContext(ctx, outPath)
	run.Dir = workdir
	runResultValue, err := runCommand(run, outPath, env)
	if err != nil {
		return runResultValue, err
	}

	// Keep compiler diagnostics (warnings) alongside the program's stderr.
	result := runResultValue
	if compileResult.Stderr != "" {
		result.Stderr = compileResult.Stderr + runResultValue.Stderr
	}
	return result, nil
}

// configureCommand isolates cmd in its own process group/tree (see the
// platform files), kills the whole tree on context cancellation, and bounds
// how long Run waits for inherited stdout/stderr pipes to close. It is
// applied in runCommand so every spawned command (interpreter runs,
// `go run`, rustc compile and the compiled binary) gets it.
func configureCommand(cmd *exec.Cmd) {
	configureProcessGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	cmd.Cancel = func() error {
		return killProcessTree(cmd)
	}
}

func runCommand(cmd *exec.Cmd, name string, env []string) (runResult, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Env = env // nil = inherit parent environment
	configureCommand(cmd)

	err := cmd.Run()
	result := runResult{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}
	if err == nil {
		result.ExitCode = 0
		return result, nil
	}
	if state := cmd.ProcessState; state != nil {
		result.ExitCode = state.ExitCode()
		return result, nil
	}
	return result, fmt.Errorf("start %q: %w", name, err)
}

func (g *Group) runtimeEnabled(spec languageSpec) bool {
	if g.runtimes[spec.runtime] {
		return true
	}
	// rust maps to configured runtime "rust" but the executable is "rustc";
	// accept either spelling in tools.code.runtimes.
	return spec.binary != spec.runtime && g.runtimes[spec.binary]
}

func (g *Group) resolveWorkdir(requested string) (string, error) {
	dir := strings.TrimSpace(requested)
	if dir == "" {
		dir = g.workspaceDir
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(g.workspaceDir, dir)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve workdir %q: %w", requested, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("workdir %q does not exist", abs)
		}
		return "", fmt.Errorf("stat workdir %q: %w", abs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workdir %q is not a directory", abs)
	}
	return abs, nil
}
