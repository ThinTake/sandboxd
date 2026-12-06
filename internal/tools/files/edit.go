package files

import (
	"context"
	"os"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type editArgs struct {
	Path       string `json:"path"`
	OldString  string `json:"oldString"`
	NewString  string `json:"newString"`
	ReplaceAll bool   `json:"replaceAll,omitempty"`
}

func (g *Group) edit(ctx context.Context, args editArgs) *mcp.CallToolResult {
	_ = ctx

	path, err := g.guard.Resolve(args.Path)
	if err != nil {
		return errorf("edit: %v", err)
	}
	if args.OldString == "" {
		return errorf("edit: oldString must not be empty")
	}

	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return errorf("edit: file %q does not exist", path)
		}
		return errorf("edit: stat %q: %v", path, err)
	}
	if info.IsDir() {
		return errorf("edit: %q is a directory, not a file", path)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return errorf("edit: read %q: %v", path, err)
	}
	content := string(data)
	count := strings.Count(content, args.OldString)
	if count == 0 {
		return errorf("edit: oldString was not found in %q", path)
	}
	if count > 1 && !args.ReplaceAll {
		return errorf("edit: oldString matches %d times in %q; provide more surrounding context or set replaceAll:true", count, path)
	}

	var updated string
	if args.ReplaceAll {
		updated = strings.ReplaceAll(content, args.OldString, args.NewString)
	} else {
		updated = strings.Replace(content, args.OldString, args.NewString, 1)
	}

	if err := writeFileAtomic(path, []byte(updated), info.Mode().Perm()); err != nil {
		return errorf("edit: %v", err)
	}
	replaced := count
	if !args.ReplaceAll {
		replaced = 1
	}
	return textResult("edited %s: replaced %d occurrence(s), %d -> %d bytes", path, replaced, len(data), len(updated))
}
