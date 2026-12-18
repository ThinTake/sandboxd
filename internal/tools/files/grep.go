package files

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ThinTake/sandboxd/internal/agentenv"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	grepDefaultLimit = 100
	grepMaxLimit     = 10000
	grepTimeout      = 30 * time.Second
	grepPreviewRunes = 500
)

type grepArgs struct {
	Pattern       string `json:"pattern"`
	Path          string `json:"path,omitempty"`
	Include       string `json:"include,omitempty"`
	Literal       bool   `json:"literal,omitempty"`
	CaseSensitive bool   `json:"caseSensitive,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

// grepArgsWire exists so UnmarshalJSON can distinguish an omitted
// caseSensitive field (default true) from an explicit false.
type grepArgsWire struct {
	Pattern       string `json:"pattern"`
	Path          string `json:"path,omitempty"`
	Include       string `json:"include,omitempty"`
	Literal       bool   `json:"literal,omitempty"`
	CaseSensitive *bool  `json:"caseSensitive,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

// UnmarshalJSON defaults caseSensitive to true when it is omitted.
func (a *grepArgs) UnmarshalJSON(data []byte) error {
	var wire grepArgsWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	a.Pattern = wire.Pattern
	a.Path = wire.Path
	a.Include = wire.Include
	a.Literal = wire.Literal
	a.CaseSensitive = wire.CaseSensitive == nil || *wire.CaseSensitive
	a.Limit = wire.Limit
	return nil
}

type grepMatch struct {
	path    string
	line    int
	preview string
}

func (g *Group) grep(ctx context.Context, args grepArgs) *mcp.CallToolResult {
	pattern := args.Pattern
	if pattern == "" {
		return errorf("grep: pattern is required")
	}

	base := args.Path
	if strings.TrimSpace(base) == "" {
		base = g.guard.Workspace()
	}
	target, err := g.guard.Resolve(base)
	if err != nil {
		return errorf("grep: %v", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return errorf("grep: stat %q: %v", target, err)
	}

	limit := args.Limit
	if limit <= 0 {
		limit = grepDefaultLimit
	}
	if limit > grepMaxLimit {
		limit = grepMaxLimit
	}

	runCtx, cancel := context.WithTimeout(ctx, grepTimeout)
	defer cancel()

	matches, truncated, searchErr := grepWithRipgrepGuarded(runCtx, cancel, g.guard, target, info.IsDir(), args, limit)
	if errors.Is(searchErr, exec.ErrNotFound) {
		matches, truncated, searchErr = grepFallbackWithGuard(runCtx, g.guard, target, info.IsDir(), args, limit)
	}
	if searchErr != nil {
		if runCtx.Err() == context.DeadlineExceeded {
			return errorf("grep: timed out after %s", grepTimeout)
		}
		return errorf("grep: %v", searchErr)
	}

	var b strings.Builder
	for _, match := range matches {
		fmt.Fprintf(&b, "%s:%d: %s\n", match.path, match.line, match.preview)
	}
	if truncated {
		fmt.Fprintf(&b, "[truncated: showing first %d matches; increase limit for more]\n", limit)
	}
	if len(matches) == 0 {
		return textResult("No matches found for %q.", pattern)
	}
	return textResult("%s", b.String())
}

// grepWithRipgrep runs `rg --json` following symlinks (legacy behaviour,
// preserved for direct callers/tests).
func grepWithRipgrep(ctx context.Context, cancel context.CancelFunc, target string, isDir bool, args grepArgs, limit int) ([]grepMatch, bool, error) {
	return grepWithRipgrepGuarded(ctx, cancel, nil, target, isDir, args, limit)
}

// grepWithRipgrepGuarded is grepWithRipgrep with PathGuard awareness: when
// external paths are disallowed it passes --no-follow so rg neither follows
// symlinked directories nor reads symlinked files pointing outside.
// It stops reading and cancels the process as soon as limit+1 matches were
// seen so very broad searches stay bounded.
func grepWithRipgrepGuarded(ctx context.Context, cancel context.CancelFunc, guard *PathGuard, target string, isDir bool, args grepArgs, limit int) ([]grepMatch, bool, error) {
	rgPath, err := exec.LookPath("rg")
	if err != nil {
		return nil, false, exec.ErrNotFound
	}

	cmdArgs := []string{"--json", "--no-config", "--color", "never"}
	if guard != nil && !guard.AllowExternal() {
		cmdArgs = append(cmdArgs, "--no-follow")
	}
	if args.Literal {
		cmdArgs = append(cmdArgs, "--fixed-strings")
	}
	if !args.CaseSensitive {
		cmdArgs = append(cmdArgs, "-i")
	}
	if args.Include != "" {
		cmdArgs = append(cmdArgs, "--glob", args.Include)
	}
	cmdArgs = append(cmdArgs, "--", args.Pattern)

	workDir := target
	if isDir {
		cmdArgs = append(cmdArgs, ".")
	} else {
		workDir = filepath.Dir(target)
		cmdArgs = append(cmdArgs, filepath.Base(target))
	}

	cmd := exec.CommandContext(ctx, rgPath, cmdArgs...)
	cmd.Dir = workDir
	cmd.Env = agentenv.SanitizeEnviron(os.Environ())
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)

	var matches []grepMatch
	truncated := false
	for scanner.Scan() {
		var event struct {
			Type string `json:"type"`
			Data struct {
				Path struct {
					Text string `json:"text"`
				} `json:"path"`
				LineNumber int `json:"line_number"`
				Lines      struct {
					Text string `json:"text"`
				} `json:"lines"`
			} `json:"data"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			continue
		}
		if event.Type != "match" {
			continue
		}
		reported := event.Data.Path.Text
		if !filepath.IsAbs(reported) {
			reported = filepath.Join(workDir, reported)
		}
		matches = append(matches, grepMatch{
			path:    filepath.Clean(reported),
			line:    event.Data.LineNumber,
			preview: truncatePreview(event.Data.Lines.Text),
		})
		if len(matches) > limit {
			truncated = true
			cancel()
			break
		}
	}
	scanErr := scanner.Err()
	waitErr := cmd.Wait()

	if truncated {
		return matches[:limit], true, nil
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) && exitErr.ExitCode() == 1 {
			// rg uses exit status 1 for "no matches".
			return nil, false, nil
		}
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return nil, false, fmt.Errorf("ripgrep: %v: %s", waitErr, detail)
		}
		return nil, false, waitErr
	}
	if scanErr != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, false, scanErr
	}
	return matches, false, nil
}

// grepFallback implements the search in pure Go when ripgrep is unavailable.
func grepFallback(ctx context.Context, target string, isDir bool, args grepArgs, limit int) ([]grepMatch, bool, error) {
	return grepFallbackWithGuard(ctx, nil, target, isDir, args, limit)
}

// grepFallbackWithGuard is grepFallback with PathGuard awareness: when
// external paths are disallowed, candidates whose symlink-evaluated target
// escapes the workspace are skipped (WalkDir does not descend symlinked
// dirs, but symlinked files pass the IsDir check and would otherwise be
// read). Internal symlinks keep working. A nil guard allows every path.
func grepFallbackWithGuard(ctx context.Context, guard *PathGuard, target string, isDir bool, args grepArgs, limit int) ([]grepMatch, bool, error) {
	expression := args.Pattern
	if args.Literal {
		expression = regexp.QuoteMeta(expression)
	}
	if !args.CaseSensitive {
		expression = "(?i)" + expression
	}
	re, err := regexp.Compile(expression)
	if err != nil {
		return nil, false, fmt.Errorf("invalid regular expression %q: %w", args.Pattern, err)
	}

	var matches []grepMatch
	errStop := errors.New("grep limit reached")
	collect := func(filePath string) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if guard != nil && !guard.PathWithinWorkspace(filePath) {
			return nil
		}
		data, err := os.ReadFile(filePath)
		if err != nil {
			return nil
		}
		if bytes.IndexByte(data, 0) >= 0 {
			// Binary file; ripgrep skips these by default.
			return nil
		}
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			if !re.MatchString(line) {
				continue
			}
			matches = append(matches, grepMatch{
				path:    filePath,
				line:    i + 1,
				preview: truncatePreview(line),
			})
			if len(matches) > limit {
				return errStop
			}
		}
		return nil
	}

	if !isDir {
		if args.Include != "" && !matchInclude(args.Include, filepath.Base(target)) {
			return nil, false, nil
		}
		if err := collect(target); err != nil && !errors.Is(err, errStop) {
			return nil, false, err
		}
	} else {
		walkErr := filepath.WalkDir(target, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
			rel, relErr := filepath.Rel(target, p)
			if relErr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if p == target {
					return nil
				}
				if d.Name() == ".git" || strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			if args.Include != "" && !matchInclude(args.Include, rel) {
				return nil
			}
			return collect(p)
		})
		if walkErr != nil && !errors.Is(walkErr, errStop) {
			return nil, false, walkErr
		}
	}

	truncated := len(matches) > limit
	if truncated {
		matches = matches[:limit]
	}
	return matches, truncated, nil
}

func matchInclude(include, rel string) bool {
	include = filepath.ToSlash(include)
	rel = filepath.ToSlash(rel)
	if strings.Contains(include, "/") {
		return matchGlob(include, rel)
	}
	ok, err := path.Match(include, path.Base(rel))
	return err == nil && ok
}

func truncatePreview(line string) string {
	line = strings.TrimRight(line, "\r\n")
	if utf8.RuneCountInString(line) <= grepPreviewRunes {
		return line
	}
	runes := []rune(line)
	return string(runes[:grepPreviewRunes]) + "...[truncated]"
}
