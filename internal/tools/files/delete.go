package files

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type deleteArgs struct {
	Path      string `json:"path"`
	Recursive bool   `json:"recursive,omitempty"`
}

func (g *Group) del(ctx context.Context, args deleteArgs) *mcp.CallToolResult {
	_ = ctx

	path, err := g.guard.Resolve(args.Path)
	if err != nil {
		return errorf("delete: %v", err)
	}
	if err := g.ensureDeletable(path); err != nil {
		return errorf("delete: %v", err)
	}

	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return errorf("delete: %q does not exist", path)
		}
		return errorf("delete: stat %q: %v", path, err)
	}

	if info.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return errorf("delete: read directory %q: %v", path, err)
		}
		if len(entries) > 0 && !args.Recursive {
			return errorf("delete: directory %q is not empty; set recursive:true to delete it", path)
		}
		if args.Recursive {
			if err := os.RemoveAll(path); err != nil {
				return errorf("delete: remove directory %q: %v", path, err)
			}
		} else if err := os.Remove(path); err != nil {
			return errorf("delete: remove directory %q: %v", path, err)
		}
		return textResult("deleted directory %s", path)
	}

	if err := os.Remove(path); err != nil {
		return errorf("delete: remove %q: %v", path, err)
	}
	return textResult("deleted file %s", path)
}

// ensureDeletable refuses the workspace root and filesystem roots. The guard
// has already restricted the path to the workspace when external paths are
// disabled.
func (g *Group) ensureDeletable(path string) error {
	clean := filepath.Clean(path)
	if sameFilePath(clean, filepath.Clean(g.guard.Workspace())) {
		return fmt.Errorf("refusing to delete the workspace root %q", clean)
	}
	if filepath.Dir(clean) == clean {
		return fmt.Errorf("refusing to delete filesystem root %q", clean)
	}
	volume := filepath.VolumeName(clean)
	if volume != "" && (clean == volume || clean == volume+string(os.PathSeparator)) {
		return fmt.Errorf("refusing to delete filesystem root %q", clean)
	}
	return nil
}
