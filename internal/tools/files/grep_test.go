package files

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestGrepLiteralVsRegex(t *testing.T) {
	group, dir := newTestGroup(t, false)
	mustWrite(t, filepath.Join(dir, "sample.txt"), "a.b literal\naxb regex\nFoo upper\nfoo lower\n")

	tests := []struct {
		name        string
		args        grepArgs
		wantLines   []string
		unwanted    []string
		truncated   bool
		wantNoMatch bool
	}{
		{
			name:      "literal dot matches only literal",
			args:      grepArgs{Pattern: "a.b", Literal: true, CaseSensitive: true},
			wantLines: []string{"sample.txt:1: a.b literal"},
			unwanted:  []string{"axb regex"},
		},
		{
			name:      "regex dot matches both",
			args:      grepArgs{Pattern: "a.b", CaseSensitive: true},
			wantLines: []string{"sample.txt:1: a.b literal", "sample.txt:2: axb regex"},
		},
		{
			name:      "case sensitive misses uppercase",
			args:      grepArgs{Pattern: "foo", CaseSensitive: true},
			wantLines: []string{"sample.txt:4: foo lower"},
			unwanted:  []string{"Foo upper"},
		},
		{
			name:      "case insensitive finds both",
			args:      grepArgs{Pattern: "foo", CaseSensitive: false},
			wantLines: []string{"sample.txt:3: Foo upper", "sample.txt:4: foo lower"},
		},
		{
			name:        "no matches",
			args:        grepArgs{Pattern: "does-not-exist", CaseSensitive: true},
			wantNoMatch: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := group.grep(testCtx, tt.args)
			text := requireNoToolError(t, result)
			if tt.wantNoMatch {
				if !strings.Contains(text, "No matches found") {
					t.Fatalf("grep result = %q, want no-match message", text)
				}
				return
			}
			for _, want := range tt.wantLines {
				if !strings.Contains(text, want) {
					t.Errorf("grep result missing %q:\n%s", want, text)
				}
			}
			for _, unwanted := range tt.unwanted {
				if strings.Contains(text, unwanted) {
					t.Errorf("grep result unexpectedly contains %q:\n%s", unwanted, text)
				}
			}
		})
	}
}

func TestGrepIncludeAndLimit(t *testing.T) {
	group, dir := newTestGroup(t, false)
	mustWrite(t, filepath.Join(dir, "sub", "main.go"), "a.b go\n")
	mustWrite(t, filepath.Join(dir, "sub", "other.txt"), "a.b text\n")

	includeResult := group.grep(testCtx, grepArgs{
		Pattern:       "a.b",
		Path:          "sub",
		Include:       "*.go",
		Literal:       true,
		CaseSensitive: true,
	})
	includeText := requireNoToolError(t, includeResult)
	if !strings.Contains(includeText, "main.go:1: a.b go") {
		t.Errorf("include filter missed main.go: %s", includeText)
	}
	if strings.Contains(includeText, "other.txt") {
		t.Errorf("include filter did not exclude other.txt: %s", includeText)
	}

	limitResult := group.grep(testCtx, grepArgs{Pattern: "a.b", CaseSensitive: true, Limit: 1})
	limitText := requireNoToolError(t, limitResult)
	if !strings.Contains(limitText, "[truncated: showing first 1") {
		t.Errorf("limit result missing truncation marker: %s", limitText)
	}
}

func TestGrepFallbackLiteralVsRegex(t *testing.T) {
	group, dir := newTestGroup(t, false)
	mustWrite(t, filepath.Join(dir, "sample.txt"), "a.b literal\naxb regex\n")

	literal, _, err := grepFallback(testCtx, dir, true, grepArgs{Pattern: "a.b", Literal: true, CaseSensitive: true}, 100)
	if err != nil {
		t.Fatalf("grepFallback(literal) error = %v", err)
	}
	if len(literal) != 1 || literal[0].line != 1 {
		t.Fatalf("grepFallback(literal) = %#v, want only line 1", literal)
	}

	regex, _, err := grepFallback(testCtx, dir, true, grepArgs{Pattern: "a.b", CaseSensitive: true}, 100)
	if err != nil {
		t.Fatalf("grepFallback(regex) error = %v", err)
	}
	if len(regex) != 2 {
		t.Fatalf("grepFallback(regex) = %#v, want two matches", regex)
	}
	_ = group
}
