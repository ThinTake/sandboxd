// Package shell implements the sandboxd `shell` MCP tool group: foreground and
// background command execution plus log inspection and process-tree signals.
package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ThinTake/sandboxd/internal/agentenv"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GroupName is the name reported by the shell tool group.
const GroupName = "shell"

const (
	// DefaultMaxOutputBytes mirrors config.Default().Tools.Shell.MaxOutputBytes.
	DefaultMaxOutputBytes = 51200
	// DefaultTimeout mirrors config.Default().Tools.Shell.DefaultTimeoutMs.
	DefaultTimeout = 120 * time.Second
)

// Options configures a shell tool group.
type Options struct {
	// WorkspaceDir is the default working directory for commands.
	WorkspaceDir string
	// LogDir receives one <job_id>.log file per command.
	LogDir string
	// ShellBin is the shell invoked as `ShellBin -c <command>`.
	ShellBin string
	// DefaultTimeout is used for foreground commands that omit timeout.
	DefaultTimeout time.Duration
	// MaxOutputBytes caps inline foreground output; the full log is always kept.
	MaxOutputBytes int
	// PathStore, when set, supplies extra directories prepended to PATH
	// for every command (read live, so web UI changes apply immediately).
	// Nil means inherit the daemon's PATH unchanged.
	PathStore *agentenv.Store
	// ScriptsDir holds the toolchain installer scripts run by the
	// install_toolchain tool. Empty means DefaultScriptsDir.
	ScriptsDir string
}

// Group implements mcpserver.ToolGroup for shell command execution.
type Group struct {
	workspaceDir   string
	shellBin       string
	defaultTimeout time.Duration
	maxOutputBytes int
	pathStore      *agentenv.Store
	scriptsDir     string
	jobs           *Manager
	// installMu serializes install_toolchain runs so two installs
	// cannot race on the same toolchain prefix.
	installMu sync.Mutex
}

// environ returns the environment for a spawned shell: the daemon's
// environment with the configured extra PATH directories prepended.
func (g *Group) environ() []string {
	if g.pathStore == nil {
		return nil // nil Cmd.Env = inherit parent environment
	}
	return g.pathStore.Environ(os.Environ())
}

// NewGroup builds a shell tool group. Zero values fall back to the defaults
// used by config.Default().
func NewGroup(opts Options) *Group {
	if strings.TrimSpace(opts.WorkspaceDir) == "" {
		opts.WorkspaceDir = "."
	}
	if strings.TrimSpace(opts.LogDir) == "" {
		opts.LogDir = filepath.Join(os.TempDir(), "sandboxd-logs")
	}
	if strings.TrimSpace(opts.ShellBin) == "" {
		opts.ShellBin = "/bin/bash"
	}
	if opts.DefaultTimeout <= 0 {
		opts.DefaultTimeout = DefaultTimeout
	}
	if opts.MaxOutputBytes <= 0 {
		opts.MaxOutputBytes = DefaultMaxOutputBytes
	}
	scriptsDir := strings.TrimSpace(opts.ScriptsDir)
	if scriptsDir == "" {
		scriptsDir = DefaultScriptsDir
	}
	return &Group{
		workspaceDir:   opts.WorkspaceDir,
		shellBin:       opts.ShellBin,
		defaultTimeout: opts.DefaultTimeout,
		maxOutputBytes: opts.MaxOutputBytes,
		pathStore:      opts.PathStore,
		scriptsDir:     scriptsDir,
		jobs:           NewManager(opts.LogDir, opts.PathStore),
	}
}

// Name implements mcpserver.ToolGroup.
func (g *Group) Name() string { return GroupName }

// LiveJobPIDs returns the PIDs of running background shell jobs, for
// process-source classification in the web UI.
func (g *Group) LiveJobPIDs() map[int]bool {
	if g == nil || g.jobs == nil {
		return nil
	}
	return g.jobs.RunningPIDs()
}

// Shutdown implements mcpserver.ToolGroup. It terminates every background job
// that is still running.
func (g *Group) Shutdown(ctx context.Context) error {
	if g == nil || g.jobs == nil {
		return nil
	}
	return g.jobs.Shutdown(ctx)
}

// Register adds the shell tools to s. It is only called for enabled groups.
func (g *Group) Register(s *mcp.Server) error {
	if s == nil {
		return fmt.Errorf("shell: cannot register on a nil MCP server")
	}

	s.AddTool(toolDefinition(
		"shell",
		"Run a shell command with `shell_bin -c`. Foreground commands run in their own process group, are killed as a whole on timeout, and return combined stdout/stderr plus an exit code and log path. Background commands return a job_id immediately; use shell_output and shell_kill to inspect or stop them.",
		`{
  "type": "object",
  "properties": {
    "command": {"type": "string", "description": "Shell command to execute."},
    "workdir": {"type": "string", "description": "Working directory, relative to the workspace unless absolute. Defaults to the workspace."},
    "timeout": {"type": "integer", "description": "Foreground timeout in milliseconds (default from configuration, 120000). Ignored for background jobs unless explicitly set."},
    "background": {"type": "boolean", "description": "Start the command in the background and return immediately (default false)."}
  },
  "required": ["command"]
}`,
	), toolHandler(g.shell))

	s.AddTool(toolDefinition(
		"shell_output",
		"Read a background job's status and paginated log output. Offset and limit are byte offsets into the job log.",
		`{
  "type": "object",
  "properties": {
    "job_id": {"type": "string", "description": "Job identifier returned by shell with background=true."},
    "offset": {"type": "integer", "description": "Byte offset into the log (default 0)."},
    "limit": {"type": "integer", "description": "Maximum bytes to return (default 50 KiB)."}
  },
  "required": ["job_id"]
}`,
	), toolHandler(g.shellOutput))

	s.AddTool(toolDefinition(
		"shell_kill",
		"Signal a background job's process group. TERM is the default; use KILL for an immediate kill.",
		`{
  "type": "object",
  "properties": {
    "job_id": {"type": "string", "description": "Job identifier returned by shell with background=true."},
    "signal": {"type": "string", "description": "Signal to send: TERM (default) or KILL."}
  },
  "required": ["job_id"]
}`,
	), toolHandler(g.shellKill))

	s.AddTool(toolDefinition(
		"install_toolchain",
		"Install an on-demand language toolchain (go, node, rust, or bun) by running its installer script. Python 3 and bash are preinstalled; this adds the rest. The install runs under the agent's home directory, so it persists across container recreations, and is idempotent — calling it when the toolchain is already present reports already_installed. It can take several minutes (rust the longest); only one install runs at a time. Afterwards the runtime is usable via code_run and new shells.",
		`{
  "type": "object",
  "properties": {
    "name": {"type": "string", "enum": ["go", "node", "rust", "bun"], "description": "The toolchain to install."},
    "version": {"type": "string", "description": "Optional pinned version (e.g. 1.24.5 for go, 22.14.0 for node, 1.82.0 or stable for rust, 1.2.19 or latest for bun). Omit for the script default. A pinned version reinstalls (FORCE=1) even when a toolchain is already present."}
  },
  "required": ["name"]
}`,
	), toolHandler(g.installToolchain))

	return nil
}

func toolDefinition(name, description, schema string) *mcp.Tool {
	return &mcp.Tool{
		Name:        name,
		Description: description,
		InputSchema: json.RawMessage(schema),
	}
}

// toolHandler decodes JSON arguments into In and converts returned errors into
// MCP tool errors, matching the files group behavior.
func toolHandler[In any](fn func(context.Context, In) *mcp.CallToolResult) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in In
		if req == nil || req.Params == nil {
			return errorResult("invalid arguments: request parameters are missing"), nil
		}
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
				return errorResult("invalid arguments: %s", err.Error()), nil
			}
		}
		return fn(ctx, in), nil
	}
}

func textResult(format string, args ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}},
	}
}

func errorResult(format string, args ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}},
	}
}
