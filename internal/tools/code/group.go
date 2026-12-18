// Package code implements the sandboxd `code` MCP tool group: run a snippet in
// an isolated temporary directory with the configured language runtime.
package code

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ThinTake/sandboxd/internal/agentenv"
)

// GroupName is the name reported by the code tool group.
const GroupName = "code"

// DefaultTimeout mirrors config.Default().Tools.Code.DefaultTimeoutMs.
const DefaultTimeout = 60 * time.Second

// Options configures a code tool group.
type Options struct {
	// WorkspaceDir is the default working directory for snippets.
	WorkspaceDir string
	// DefaultTimeout is used when a call omits timeout.
	DefaultTimeout time.Duration
	// Runtimes lists runtime names that may be used (python3, node, go, rust,
	// bash). Languages whose runtime is absent are rejected.
	Runtimes []string
	// PathStore, when set, supplies extra directories prepended to PATH:
	// runtimes are looked up through them and snippets inherit the
	// resulting environment. Nil means use the daemon's PATH unchanged.
	PathStore *agentenv.Store
}

// Group implements mcpserver.ToolGroup for code execution.
type Group struct {
	workspaceDir   string
	defaultTimeout time.Duration
	runtimes       map[string]bool
	runtimeOrder   []string
	pathStore      *agentenv.Store
}

// NewGroup builds a code tool group.
func NewGroup(opts Options) *Group {
	if strings.TrimSpace(opts.WorkspaceDir) == "" {
		opts.WorkspaceDir = "."
	}
	if opts.DefaultTimeout <= 0 {
		opts.DefaultTimeout = DefaultTimeout
	}
	runtimes := make(map[string]bool, len(opts.Runtimes))
	order := make([]string, 0, len(opts.Runtimes))
	for _, runtime := range opts.Runtimes {
		runtime = strings.TrimSpace(runtime)
		if runtime == "" || runtimes[runtime] {
			continue
		}
		runtimes[runtime] = true
		order = append(order, runtime)
	}
	return &Group{
		workspaceDir:   opts.WorkspaceDir,
		defaultTimeout: opts.DefaultTimeout,
		runtimes:       runtimes,
		runtimeOrder:   order,
		pathStore:      opts.PathStore,
	}
}

// Name implements mcpserver.ToolGroup.
func (g *Group) Name() string { return GroupName }

// Shutdown implements mcpserver.ToolGroup. Snippets are synchronous and own no
// long-lived resources.
func (g *Group) Shutdown(context.Context) error { return nil }

// Register adds code_run to s. It is only called for enabled groups.
func (g *Group) Register(s *mcp.Server) error {
	if s == nil {
		return fmt.Errorf("code: cannot register on a nil MCP server")
	}
	s.AddTool(toolDefinition(
		"code_run",
		"Run a short code snippet in an isolated temporary directory. The language runtime must be enabled in tools.code.runtimes; stdout and stderr are returned separately.",
		`{
  "type": "object",
  "properties": {
    "language": {"type": "string", "enum": ["python", "node", "go", "rust", "bash"], "description": "Snippet language."},
    "code": {"type": "string", "description": "Source code to execute."},
    "workdir": {"type": "string", "description": "Working directory, relative to the workspace unless absolute. Defaults to the workspace."},
    "timeout": {"type": "integer", "description": "Timeout in milliseconds (default from configuration, 60000)."}
  },
  "required": ["language", "code"]
}`,
	), toolHandler(g.codeRun))
	return nil
}

func toolDefinition(name, description, schema string) *mcp.Tool {
	return &mcp.Tool{
		Name:        name,
		Description: description,
		InputSchema: json.RawMessage(schema),
	}
}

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
