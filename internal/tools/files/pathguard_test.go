package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathGuardResolve(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()
	guard := NewPathGuard(workspace, false)

	insideFile := filepath.Join(workspace, "sub", "file.txt")
	mustWrite(t, insideFile, "inside")

	tests := []struct {
		name    string
		path    string
		wantErr bool
		want    string
	}{
		{
			name: "relative path inside workspace",
			path: filepath.Join("sub", "file.txt"),
			want: filepath.Clean(insideFile),
		},
		{
			name: "absolute path inside workspace",
			path: insideFile,
			want: filepath.Clean(insideFile),
		},
		{
			name: "not yet existing nested path inside workspace",
			path: filepath.Join("new", "dir", "file.txt"),
			want: filepath.Join(workspace, "new", "dir", "file.txt"),
		},
		{
			name:    "parent escape",
			path:    filepath.Join("..", "outside.txt"),
			wantErr: true,
		},
		{
			name:    "absolute path outside workspace",
			path:    filepath.Join(outside, "outside.txt"),
			wantErr: true,
		},
		{
			name:    "empty path",
			path:    "",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := guard.Resolve(tt.path)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Resolve(%q) = %q, nil; want error", tt.path, got)
				}
				if !strings.Contains(err.Error(), "escapes workspace") && tt.name != "empty path" {
					t.Fatalf("Resolve(%q) error = %v, want escape error", tt.path, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Resolve(%q) error = %v", tt.path, err)
			}
			if got != filepath.Clean(tt.want) {
				t.Fatalf("Resolve(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestPathGuardAllowExternalPaths(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()

	guard := NewPathGuard(workspace, true)
	got, err := guard.Resolve(filepath.Join(outside, "file.txt"))
	if err != nil {
		t.Fatalf("Resolve(external) error = %v", err)
	}
	if got != filepath.Clean(filepath.Join(outside, "file.txt")) {
		t.Fatalf("Resolve(external) = %q, want %q", got, filepath.Join(outside, "file.txt"))
	}
}

func TestPathGuardRejectsSymlinkEscape(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()
	mustWrite(t, filepath.Join(outside, "secret.txt"), "secret")

	link := filepath.Join(workspace, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("cannot create symlinks on this host: %v", err)
	}

	guard := NewPathGuard(workspace, false)
	if got, err := guard.Resolve(filepath.Join("escape", "secret.txt")); err == nil {
		t.Fatalf("Resolve(symlink escape) = %q, nil; want error", got)
	}
	if got, err := guard.Resolve(filepath.Join("escape", "not-yet-created.txt")); err == nil {
		t.Fatalf("Resolve(new file through symlink escape) = %q, nil; want error", got)
	}
}
