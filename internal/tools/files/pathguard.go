// Package files implements the sandboxd `files` MCP tool group: read, glob,
// grep, edit, write, patch, and delete, all constrained by a PathGuard.
package files

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// PathGuard resolves tool paths and, unless external paths are explicitly
// allowed, rejects any path that escapes the configured workspace.
//
// Symlinks are evaluated on the longest existing prefix of the target so that
// reads/writes of not-yet-created files below a symlinked directory are still
// checked against the real location.
type PathGuard struct {
	workspace         string
	workspaceResolved string
	allowExternal     bool
}

// NewPathGuard builds a guard rooted at workspaceDir. Relative tool paths are
// resolved against it. allowExternal disables the workspace boundary check.
func NewPathGuard(workspaceDir string, allowExternal bool) *PathGuard {
	abs, err := filepath.Abs(workspaceDir)
	if err != nil {
		abs = filepath.Clean(workspaceDir)
	}
	resolved, err := evalExistingPath(abs)
	if err != nil {
		resolved = abs
	}
	return &PathGuard{
		workspace:         abs,
		workspaceResolved: resolved,
		allowExternal:     allowExternal,
	}
}

// Workspace returns the cleaned absolute workspace directory.
func (g *PathGuard) Workspace() string {
	if g == nil {
		return ""
	}
	return g.workspace
}

// AllowExternal reports whether paths outside the workspace are permitted.
func (g *PathGuard) AllowExternal() bool {
	return g != nil && g.allowExternal
}

// Resolve turns p into a clean absolute path. Relative paths are joined to the
// workspace. When external paths are not allowed, p (and any symlink reachable
// from it) must stay inside the workspace.
func (g *PathGuard) Resolve(p string) (string, error) {
	if g == nil {
		return "", errors.New("path guard is not configured")
	}
	if strings.TrimSpace(p) == "" {
		return "", errors.New("path is required")
	}

	var target string
	if filepath.IsAbs(p) {
		target = filepath.Clean(p)
	} else {
		target = filepath.Join(g.workspace, p)
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("resolve path %q: %w", p, err)
	}

	if g.allowExternal {
		return abs, nil
	}

	resolved, err := evalExistingPath(abs)
	if err != nil {
		return "", fmt.Errorf("resolve path %q: %w", p, err)
	}
	if !isWithin(g.workspaceResolved, resolved) {
		return "", fmt.Errorf("path %q escapes workspace %q (allow_external_paths is disabled)", p, g.workspace)
	}
	return abs, nil
}

// isWithin reports whether target is root or a descendant of root. Both paths
// must be absolute and cleaned; filepath.Rel handles Windows case folding and
// volume names.
func isWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

// evalExistingPath evaluates symlinks on the longest existing prefix of path,
// then appends the non-existing remainder unchanged. This makes it possible to
// check paths that are about to be created without requiring them to exist.
func evalExistingPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}

	current := abs
	var remainder []string
	for {
		_, statErr := os.Lstat(current)
		if statErr == nil {
			resolved, err := filepath.EvalSymlinks(current)
			if err != nil {
				return "", err
			}
			for i := len(remainder) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, remainder[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(statErr, fs.ErrNotExist) {
			return "", statErr
		}

		parent := filepath.Dir(current)
		if parent == current {
			// Reached the volume root without finding an existing component.
			return filepath.Clean(abs), nil
		}
		remainder = append(remainder, filepath.Base(current))
		current = parent
	}
}
