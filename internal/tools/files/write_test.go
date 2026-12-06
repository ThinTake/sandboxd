package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWrite(t *testing.T) {
	group, dir := newTestGroup(t, false)

	result := group.write(testCtx, writeArgs{Path: filepath.Join("nested", "dir", "file.txt"), Content: "hello world"})
	text := requireNoToolError(t, result)
	if !strings.Contains(text, "wrote 11 bytes") {
		t.Errorf("write result = %q, want 11-byte count", text)
	}
	if got := mustRead(t, filepath.Join(dir, "nested", "dir", "file.txt")); got != "hello world" {
		t.Fatalf("file content = %q, want %q", got, "hello world")
	}

	result = group.write(testCtx, writeArgs{Path: "nested/dir/file.txt", Content: "overwritten"})
	requireNoToolError(t, result)
	if got := mustRead(t, filepath.Join(dir, "nested", "dir", "file.txt")); got != "overwritten" {
		t.Fatalf("file content after overwrite = %q, want %q", got, "overwritten")
	}
}

func TestWriteExternalPathRejected(t *testing.T) {
	group, _ := newTestGroup(t, false)
	outside := t.TempDir()
	result := group.write(testCtx, writeArgs{Path: filepath.Join(outside, "file.txt"), Content: "nope"})
	requireToolError(t, result, "escapes workspace")

	if _, err := os.Stat(filepath.Join(outside, "file.txt")); !os.IsNotExist(err) {
		t.Fatalf("outside file exists after rejected write (err = %v)", err)
	}
}
