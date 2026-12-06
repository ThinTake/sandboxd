package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPatchMultiFile(t *testing.T) {
	group, dir := newTestGroup(t, false)
	mustWrite(t, filepath.Join(dir, "update.txt"), "hello\nworld\n")
	mustWrite(t, filepath.Join(dir, "move.txt"), "move me\n")
	mustWrite(t, filepath.Join(dir, "delete.txt"), "bye\n")

	patch := strings.Join([]string{
		"*** Begin Patch",
		"*** Add File: new.txt",
		"+new line 1",
		"+new line 2",
		"*** Update File: update.txt",
		"@@",
		" hello",
		"-world",
		"+there",
		"*** Update File: move.txt",
		"*** Move to: moved.txt",
		"@@",
		"-move me",
		"+move me moved",
		"*** Delete File: delete.txt",
		"*** End Patch",
		"",
	}, "\n")

	result := group.patch(testCtx, patchArgs{PatchText: patch})
	text := requireNoToolError(t, result)
	for _, want := range []string{"added: new.txt", "updated: update.txt", "moved: move.txt -> moved.txt", "deleted: delete.txt"} {
		if !strings.Contains(text, want) {
			t.Errorf("patch summary missing %q:\n%s", want, text)
		}
	}

	if got := mustRead(t, filepath.Join(dir, "new.txt")); got != "new line 1\nnew line 2\n" {
		t.Errorf("new.txt = %q", got)
	}
	if got := mustRead(t, filepath.Join(dir, "update.txt")); got != "hello\nthere\n" {
		t.Errorf("update.txt = %q", got)
	}
	if got := mustRead(t, filepath.Join(dir, "moved.txt")); got != "move me moved\n" {
		t.Errorf("moved.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "move.txt")); !os.IsNotExist(err) {
		t.Errorf("move.txt still exists after move (err = %v)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "delete.txt")); !os.IsNotExist(err) {
		t.Errorf("delete.txt still exists after delete (err = %v)", err)
	}
}

func TestPatchPreflightLeavesDiskUnchanged(t *testing.T) {
	group, dir := newTestGroup(t, false)
	mustWrite(t, filepath.Join(dir, "existing.txt"), "keep me\n")

	patch := strings.Join([]string{
		"*** Begin Patch",
		"*** Add File: new.txt",
		"+should not appear",
		"*** Update File: missing.txt",
		"@@",
		"-nothing",
		"+nothing",
		"*** End Patch",
		"",
	}, "\n")

	result := group.patch(testCtx, patchArgs{PatchText: patch})
	requireToolError(t, result, "missing.txt")

	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !os.IsNotExist(err) {
		t.Errorf("new.txt was created despite pre-flight failure (err = %v)", err)
	}
	if got := mustRead(t, filepath.Join(dir, "existing.txt")); got != "keep me\n" {
		t.Errorf("existing.txt changed = %q", got)
	}
}

func TestPatchHunkMismatchLeavesDiskUnchanged(t *testing.T) {
	group, dir := newTestGroup(t, false)
	mustWrite(t, filepath.Join(dir, "existing.txt"), "keep me\n")

	patch := strings.Join([]string{
		"*** Begin Patch",
		"*** Add File: new.txt",
		"+should not appear",
		"*** Update File: existing.txt",
		"@@",
		"-not present",
		"+replacement",
		"*** End Patch",
		"",
	}, "\n")

	result := group.patch(testCtx, patchArgs{PatchText: patch})
	requireToolError(t, result, "does not match")

	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !os.IsNotExist(err) {
		t.Errorf("new.txt was created despite hunk failure (err = %v)", err)
	}
	if got := mustRead(t, filepath.Join(dir, "existing.txt")); got != "keep me\n" {
		t.Errorf("existing.txt changed = %q", got)
	}
}

func TestPatchParseError(t *testing.T) {
	group, _ := newTestGroup(t, false)
	result := group.patch(testCtx, patchArgs{PatchText: "*** Begin Patch\n*** Add File: a.txt\n+x\n"})
	requireToolError(t, result, "End Patch")
}
