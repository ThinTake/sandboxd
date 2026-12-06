package files

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	globDefaultLimit = 100
	globMaxLimit     = 10000
	globTimeout      = 30 * time.Second
)

type globArgs struct {
	Pattern string `json:"pattern"`
	Path    string `json:"path,omitempty"`
	Hidden  bool   `json:"hidden,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

type globMatch struct {
	abs   string
	rel   string
	mtime time.Time
}

func (g *Group) glob(ctx context.Context, args globArgs) *mcp.CallToolResult {
	pattern := strings.TrimSpace(args.Pattern)
	if pattern == "" {
		return errorf("glob: pattern is required")
	}

	base := args.Path
	if strings.TrimSpace(base) == "" {
		base = g.guard.Workspace()
	}
	root, err := g.guard.Resolve(base)
	if err != nil {
		return errorf("glob: %v", err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return errorf("glob: stat %q: %v", root, err)
	}
	if !info.IsDir() {
		return errorf("glob: %q is not a directory", root)
	}

	pattern = filepath.ToSlash(pattern)
	if filepath.IsAbs(args.Pattern) {
		rel, err := filepath.Rel(root, filepath.Clean(args.Pattern))
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return errorf("glob: pattern %q is outside search root %q", args.Pattern, root)
		}
		pattern = filepath.ToSlash(rel)
	}
	pattern = strings.TrimPrefix(pattern, "./")

	limit := args.Limit
	if limit <= 0 {
		limit = globDefaultLimit
	}
	if limit > globMaxLimit {
		limit = globMaxLimit
	}

	runCtx, cancel := context.WithTimeout(ctx, globTimeout)
	defer cancel()

	var matches []globMatch
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// Skip entries we cannot inspect rather than failing the whole glob.
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		select {
		case <-runCtx.Done():
			return runCtx.Err()
		default:
		}

		if d.IsDir() {
			if p == root {
				return nil
			}
			name := d.Name()
			if !args.Hidden && (name == ".git" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !args.Hidden && strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		// Symlinked files pass the IsDir check above; when external paths
		// are disallowed, never list a candidate whose evaluated target
		// escapes the workspace. Internal symlinks keep working.
		if !g.guard.PathWithinWorkspace(p) {
			return nil
		}

		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !matchGlob(pattern, rel) {
			return nil
		}
		entryInfo, err := d.Info()
		if err != nil {
			return nil
		}
		matches = append(matches, globMatch{abs: p, rel: rel, mtime: entryInfo.ModTime()})
		return nil
	})
	if walkErr != nil {
		if runCtx.Err() == context.DeadlineExceeded {
			return errorf("glob: timed out after %s", globTimeout)
		}
		return errorf("glob: %v", walkErr)
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].mtime.Equal(matches[j].mtime) {
			return matches[i].rel < matches[j].rel
		}
		return matches[i].mtime.After(matches[j].mtime)
	})

	truncated := len(matches) > limit
	if truncated {
		matches = matches[:limit]
	}

	var b strings.Builder
	for _, match := range matches {
		b.WriteString(match.rel)
		b.WriteByte('\n')
	}
	if truncated {
		fmt.Fprintf(&b, "[truncated: showing first %d matches; increase limit for more]\n", limit)
	}
	if len(matches) == 0 {
		return textResult("No files matched %q under %s.", pattern, root)
	}
	return textResult("%s", b.String())
}

// matchGlob matches a slash-separated relative path against a pattern that may
// contain ** segments. Each non-** segment is matched with path.Match so * and ?
// never cross a directory boundary.
func matchGlob(pattern, rel string) bool {
	pattern = strings.TrimPrefix(filepath.ToSlash(pattern), "./")
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "./")
	patSegs := splitGlobSegments(pattern)
	relSegs := strings.Split(rel, "/")
	return matchGlobSegments(patSegs, relSegs)
}

func splitGlobSegments(pattern string) []string {
	raw := strings.Split(pattern, "/")
	out := make([]string, 0, len(raw))
	for _, seg := range raw {
		if seg == "" {
			continue
		}
		if seg == "**" && len(out) > 0 && out[len(out)-1] == "**" {
			continue
		}
		out = append(out, seg)
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func matchGlobSegments(pattern, parts []string) bool {
	if len(pattern) == 0 {
		return len(parts) == 0
	}
	if pattern[0] == "**" {
		if matchGlobSegments(pattern[1:], parts) {
			return true
		}
		if len(parts) == 0 {
			return false
		}
		return matchGlobSegments(pattern, parts[1:])
	}
	if len(parts) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], parts[0])
	if err != nil || !ok {
		return false
	}
	return matchGlobSegments(pattern[1:], parts[1:])
}
