package files

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type writeArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (g *Group) write(ctx context.Context, args writeArgs) *mcp.CallToolResult {
	_ = ctx

	path, err := g.guard.Resolve(args.Path)
	if err != nil {
		return errorf("write: %v", err)
	}
	if err := os.MkdirAll(dirOf(path), 0o755); err != nil {
		return errorf("write: create parent directories for %q: %v", path, err)
	}

	perm := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	if err := writeFileAtomic(path, []byte(args.Content), perm); err != nil {
		return errorf("write: %v", err)
	}
	return textResult("wrote %d bytes to %s", len(args.Content), path)
}

// writeFileAtomic writes data to a temporary file in the destination directory
// and renames it into place, preserving the supplied permissions.
func writeFileAtomic(path string, data []byte, perm fs.FileMode) error {
	dir := dirOf(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory %q: %w", dir, err)
	}
	if perm == 0 {
		perm = 0o644
	}

	tmp, err := os.CreateTemp(dir, ".sandboxd-*")
	if err != nil {
		return fmt.Errorf("create temporary file in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary file %q: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temporary file %q: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary file %q: %w", tmpName, err)
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return fmt.Errorf("set permissions on temporary file %q: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace %q: %w", path, err)
	}
	return nil
}

func dirOf(path string) string {
	dir := filepath.Dir(path)
	if strings.TrimSpace(dir) == "" {
		return "."
	}
	return dir
}
