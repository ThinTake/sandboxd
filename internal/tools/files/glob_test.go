package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func globLines(text string) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "[") {
			continue
		}
		lines = append(lines, filepath.ToSlash(line))
	}
	return lines
}

func globSet(text string) map[string]bool {
	set := make(map[string]bool)
	for _, line := range globLines(text) {
		set[line] = true
	}
	return set
}

func TestGlobPatterns(t *testing.T) {
	group, dir := newTestGroup(t, false)
	for _, name := range []string{
		"a.go",
		"b.txt",
		filepath.Join("sub", "b.go"),
		filepath.Join("sub", "nested", "c.go"),
		filepath.Join(".git", "c.go"),
		filepath.Join(".hidden", "d.go"),
	} {
		mustWrite(t, filepath.Join(dir, name), "package x\n")
	}

	tests := []struct {
		name      string
		args      globArgs
		want      []string
		wantNot   []string
		truncated bool
	}{
		{
			name:    "doublestar skips dot directories by default",
			args:    globArgs{Pattern: "**/*.go"},
			want:    []string{"a.go", "sub/b.go", "sub/nested/c.go"},
			wantNot: []string{".git/c.go", ".hidden/d.go"},
		},
		{
			name: "hidden includes .git",
			args: globArgs{Pattern: "**/*.go", Hidden: true},
			want: []string{"a.go", "sub/b.go", "sub/nested/c.go", ".git/c.go", ".hidden/d.go"},
		},
		{
			name: "single star stays at one level",
			args: globArgs{Pattern: "*.go"},
			want: []string{"a.go"},
		},
		{
			name:      "limit truncates",
			args:      globArgs{Pattern: "**/*.go", Limit: 2},
			truncated: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := group.glob(testCtx, tt.args)
			text := requireNoToolError(t, result)
			set := globSet(text)
			for _, want := range tt.want {
				if !set[filepath.ToSlash(want)] {
					t.Errorf("glob result missing %q (got %v)", want, globLines(text))
				}
			}
			for _, wantNot := range tt.wantNot {
				if set[filepath.ToSlash(wantNot)] {
					t.Errorf("glob result unexpectedly contains %q", wantNot)
				}
			}
			if tt.truncated {
				if !strings.Contains(text, "[truncated: showing first 2") {
					t.Errorf("glob result missing truncation marker: %s", text)
				}
				if got := len(globLines(text)); got != 2 {
					t.Errorf("glob result line count = %d, want 2", got)
				}
			}
		})
	}
}

func TestGlobSortsByMtimeDescending(t *testing.T) {
	group, dir := newTestGroup(t, false)
	oldPath := filepath.Join(dir, "old.txt")
	newPath := filepath.Join(dir, "new.txt")
	mustWrite(t, oldPath, "old")
	mustWrite(t, newPath, "new")

	oldTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	newTime := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newPath, newTime, newTime); err != nil {
		t.Fatal(err)
	}

	result := group.glob(testCtx, globArgs{Pattern: "*.txt"})
	lines := globLines(requireNoToolError(t, result))
	if len(lines) != 2 {
		t.Fatalf("glob lines = %v, want 2", lines)
	}
	if lines[0] != "new.txt" || lines[1] != "old.txt" {
		t.Fatalf("glob order = %v, want [new.txt old.txt]", lines)
	}
}

func TestGlobPathOutsideWorkspace(t *testing.T) {
	group, _ := newTestGroup(t, false)
	result := group.glob(testCtx, globArgs{Pattern: "*.go", Path: filepath.Join("..", "outside")})
	requireToolError(t, result, "escapes workspace")
}
