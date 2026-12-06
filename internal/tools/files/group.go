package files

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GroupName is the name reported by the files tool group.
const GroupName = "files"

// Group implements mcpserver.ToolGroup for the filesystem tools.
type Group struct {
	guard *PathGuard
}

// NewGroup builds a files tool group rooted at workspaceDir. When
// allowExternalPaths is false, all tools reject paths outside the workspace.
func NewGroup(workspaceDir string, allowExternalPaths bool) *Group {
	return &Group{guard: NewPathGuard(workspaceDir, allowExternalPaths)}
}

// Name implements mcpserver.ToolGroup.
func (g *Group) Name() string { return GroupName }

// Shutdown implements mcpserver.ToolGroup. The files group owns no background
// resources.
func (g *Group) Shutdown(context.Context) error { return nil }

// Register adds the files tools to s. It is only called for enabled groups.
func (g *Group) Register(s *mcp.Server) error {
	if s == nil {
		return fmt.Errorf("files: cannot register on a nil MCP server")
	}

	s.AddTool(toolDefinition(
		"read",
		"Read a file or list a directory. Text is returned as numbered lines with 2000-line / 50 KiB pagination; images and PDFs are returned inline (up to 20 MiB); other binary files are rejected.",
		`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File or directory path, relative to the workspace unless absolute."},
    "offset": {"type": "integer", "description": "1-based line offset for text files."},
    "limit": {"type": "integer", "description": "Maximum number of lines to return (default 2000)."}
  },
  "required": ["path"]
}`,
	), toolHandler(g.read))

	s.AddTool(toolDefinition(
		"glob",
		"Find files matching a glob pattern (supports **). Results are sorted by modification time, newest first.",
		`{
  "type": "object",
  "properties": {
    "pattern": {"type": "string", "description": "Glob pattern, for example **/*.go."},
    "path": {"type": "string", "description": "Directory to search, defaults to the workspace."},
    "hidden": {"type": "boolean", "description": "Include hidden files and directories such as .git (default false)."},
    "limit": {"type": "integer", "description": "Maximum number of results (default 100)."}
  },
  "required": ["pattern"]
}`,
	), toolHandler(g.glob))

	s.AddTool(toolDefinition(
		"grep",
		"Search file contents with ripgrep (pure-Go fallback when rg is unavailable). Returns file path, line number, and a preview.",
		`{
  "type": "object",
  "properties": {
    "pattern": {"type": "string", "description": "Regular expression, or literal text when literal is true."},
    "path": {"type": "string", "description": "File or directory to search, defaults to the workspace."},
    "include": {"type": "string", "description": "Glob filter for file names, for example *.go."},
    "literal": {"type": "boolean", "description": "Treat pattern as literal text (default false)."},
    "caseSensitive": {"type": "boolean", "description": "Case-sensitive matching (default true)."},
    "limit": {"type": "integer", "description": "Maximum number of matches (default 100)."}
  },
  "required": ["pattern"]
}`,
	), toolHandler(g.grep))

	s.AddTool(toolDefinition(
		"edit",
		"Replace an exact string in a file. Ambiguous matches are rejected unless replaceAll is true. Writes atomically.",
		`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File to edit."},
    "oldString": {"type": "string", "description": "Exact text to replace."},
    "newString": {"type": "string", "description": "Replacement text."},
    "replaceAll": {"type": "boolean", "description": "Replace every occurrence (default false)."}
  },
  "required": ["path", "oldString", "newString"]
}`,
	), toolHandler(g.edit))

	s.AddTool(toolDefinition(
		"write",
		"Write a file, creating parent directories as needed. The write is atomic and the byte count is returned.",
		`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File to write."},
    "content": {"type": "string", "description": "File contents."}
  },
  "required": ["path", "content"]
}`,
	), toolHandler(g.write))

	s.AddTool(toolDefinition(
		"patch",
		"Apply a structured multi-file patch (*** Begin Patch ... *** End Patch) with add, update, move, and delete operations. All paths and hunks are validated before anything is written.",
		`{
  "type": "object",
  "properties": {
    "patchText": {"type": "string", "description": "Patch text using the *** Begin Patch / *** Update File format."}
  },
  "required": ["patchText"]
}`,
	), toolHandler(g.patch))

	s.AddTool(toolDefinition(
		"delete",
		"Delete a file or directory. Non-empty directories require recursive=true; the workspace root cannot be deleted.",
		`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File or directory to delete."},
    "recursive": {"type": "boolean", "description": "Recursively delete directory contents (default false)."}
  },
  "required": ["path"]
}`,
	), toolHandler(g.del))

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
// MCP tool errors. A tool error is returned inside CallToolResult with
// IsError=true so the client sees a normal tool result instead of a protocol
// failure.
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

func errorf(format string, args ...any) *mcp.CallToolResult {
	return errorResult(format, args...)
}
