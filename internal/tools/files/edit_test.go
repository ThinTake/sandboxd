package files

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEdit(t *testing.T) {
	tests := []struct {
		name       string
		content    string
		args       editArgs
		want       string
		wantErr    bool
		wantErrSub []string
	}{
		{
			name:    "single replacement",
			content: "alpha beta gamma\n",
			args:    editArgs{Path: "file.txt", OldString: "beta", NewString: "BETA"},
			want:    "alpha BETA gamma\n",
		},
		{
			name:    "replace all occurrences",
			content: "x one x two x\n",
			args:    editArgs{Path: "file.txt", OldString: "x", NewString: "y", ReplaceAll: true},
			want:    "y one y two y\n",
		},
		{
			name:       "zero matches",
			content:    "alpha beta\n",
			args:       editArgs{Path: "file.txt", OldString: "missing", NewString: "x"},
			wantErr:    true,
			wantErrSub: []string{"not found"},
		},
		{
			name:       "ambiguous match rejected",
			content:    "dup dup dup\n",
			args:       editArgs{Path: "file.txt", OldString: "dup", NewString: "x"},
			wantErr:    true,
			wantErrSub: []string{"matches 3 times", "replaceAll"},
		},
		{
			name:       "missing file",
			content:    "",
			args:       editArgs{Path: "missing.txt", OldString: "a", NewString: "b"},
			wantErr:    true,
			wantErrSub: []string{"does not exist"},
		},
		{
			name:       "empty old string rejected",
			content:    "abc\n",
			args:       editArgs{Path: "file.txt", OldString: "", NewString: "x"},
			wantErr:    true,
			wantErrSub: []string{"oldString must not be empty"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			group, dir := newTestGroup(t, false)
			path := filepath.Join(dir, "file.txt")
			if tt.content != "" {
				mustWrite(t, path, tt.content)
			}

			result := group.edit(testCtx, tt.args)
			if tt.wantErr {
				requireToolError(t, result, tt.wantErrSub...)
				if tt.content != "" {
					if got := mustRead(t, path); got != tt.content {
						t.Errorf("file changed after failed edit: %q", got)
					}
				}
				return
			}
			requireNoToolError(t, result)
			if got := mustRead(t, path); got != tt.want {
				t.Fatalf("file content = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEditPreservesPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not preserve POSIX permission bits")
	}

	group, dir := newTestGroup(t, false)
	path := filepath.Join(dir, "file.txt")
	mustWrite(t, path, "secret\n")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	if result := group.edit(testCtx, editArgs{Path: "file.txt", OldString: "secret", NewString: "public"}); result.IsError {
		t.Fatalf("edit error: %s", resultText(t, result))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("permissions = %o, want 600", got)
	}
	if !strings.Contains(mustRead(t, path), "public") {
		t.Fatal("edit did not update content")
	}
}
