package files

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDelete(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		group, dir := newTestGroup(t, false)
		mustWrite(t, filepath.Join(dir, "file.txt"), "bye")

		result := group.del(testCtx, deleteArgs{Path: "file.txt"})
		requireNoToolError(t, result)
		if _, err := os.Stat(filepath.Join(dir, "file.txt")); !os.IsNotExist(err) {
			t.Fatalf("file still exists (err = %v)", err)
		}
	})

	t.Run("non-empty directory requires recursive", func(t *testing.T) {
		group, dir := newTestGroup(t, false)
		mustWrite(t, filepath.Join(dir, "sub", "file.txt"), "bye")

		result := group.del(testCtx, deleteArgs{Path: "sub"})
		requireToolError(t, result, "not empty", "recursive")
		if _, err := os.Stat(filepath.Join(dir, "sub", "file.txt")); err != nil {
			t.Fatalf("directory contents removed after refusal: %v", err)
		}
	})

	t.Run("recursive directory", func(t *testing.T) {
		group, dir := newTestGroup(t, false)
		mustWrite(t, filepath.Join(dir, "sub", "nested", "file.txt"), "bye")

		result := group.del(testCtx, deleteArgs{Path: "sub", Recursive: true})
		requireNoToolError(t, result)
		if _, err := os.Stat(filepath.Join(dir, "sub")); !os.IsNotExist(err) {
			t.Fatalf("directory still exists (err = %v)", err)
		}
	})

	t.Run("empty directory without recursive", func(t *testing.T) {
		group, dir := newTestGroup(t, false)
		if err := os.Mkdir(filepath.Join(dir, "empty"), 0o755); err != nil {
			t.Fatal(err)
		}
		result := group.del(testCtx, deleteArgs{Path: "empty"})
		requireNoToolError(t, result)
	})

	t.Run("refuses workspace root", func(t *testing.T) {
		group, _ := newTestGroup(t, false)
		result := group.del(testCtx, deleteArgs{Path: "."})
		requireToolError(t, result, "workspace root")
	})

	t.Run("missing path", func(t *testing.T) {
		group, _ := newTestGroup(t, false)
		result := group.del(testCtx, deleteArgs{Path: "missing.txt"})
		requireToolError(t, result, "does not exist")
	})
}
