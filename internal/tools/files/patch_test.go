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

// Issue 1: path equality must be case-insensitive only on Windows.
func TestSameFilePathPlatformAware(t *testing.T) {
	// Factored helper, both modes, directly testable on any host.
	if sameFilePathWithCase("Foo.txt", "foo.txt", false) {
		t.Error("case-sensitive mode: Foo.txt == foo.txt, want false")
	}
	if !sameFilePathWithCase("Foo.txt", "Foo.txt", false) {
		t.Error("case-sensitive mode: Foo.txt != Foo.txt, want true")
	}
	if !sameFilePathWithCase("Foo.txt", "foo.txt", true) {
		t.Error("case-insensitive mode: Foo.txt != foo.txt, want true")
	}
	if sameFilePathWithCase("Foo.txt", "bar.txt", true) {
		t.Error("case-insensitive mode: Foo.txt == bar.txt, want false")
	}

	// The shared helper used by patch and delete follows the overridable var.
	orig := pathCaseInsensitive
	defer func() { pathCaseInsensitive = orig }()
	pathCaseInsensitive = false
	if sameFilePath("Foo.txt", "foo.txt") {
		t.Error("pathCaseInsensitive=false: Foo.txt == foo.txt, want false")
	}
	pathCaseInsensitive = true
	if !sameFilePath("Foo.txt", "foo.txt") {
		t.Error("pathCaseInsensitive=true: Foo.txt != foo.txt, want true")
	}
}

func TestDeleteEnsureDeletableCaseSensitivity(t *testing.T) {
	group, _ := newTestGroup(t, false)
	upperWorkspace := strings.ToUpper(group.guard.Workspace())

	orig := pathCaseInsensitive
	defer func() { pathCaseInsensitive = orig }()

	pathCaseInsensitive = true
	if err := group.ensureDeletable(upperWorkspace); err == nil {
		t.Error("case-insensitive mode: ensureDeletable(upper-cased workspace) = nil, want workspace-root refusal")
	}
	pathCaseInsensitive = false
	if err := group.ensureDeletable(upperWorkspace); err != nil {
		t.Errorf("case-sensitive mode: ensureDeletable(upper-cased workspace) = %v, want nil (different path on Linux)", err)
	}
}

// Issue 1: a case-only rename behaves according to host platform semantics.
func TestPatchCaseOnlyRenameFollowsHostSemantics(t *testing.T) {
	group, dir := newTestGroup(t, false)
	mustWrite(t, filepath.Join(dir, "Foo.txt"), "old\n")

	patch := strings.Join([]string{
		"*** Begin Patch",
		"*** Update File: Foo.txt",
		"*** Move to: foo.txt",
		"@@",
		"-old",
		"+new",
		"*** End Patch",
		"",
	}, "\n")

	text := requireNoToolError(t, group.patch(testCtx, patchArgs{PatchText: patch}))

	if sameFilePath(filepath.Join(dir, "Foo.txt"), filepath.Join(dir, "foo.txt")) {
		// Windows host: same file, so this is an in-place update.
		if !strings.Contains(text, "updated: Foo.txt") {
			t.Errorf("summary = %q, want updated: Foo.txt (same-file on this host)", text)
		}
		if got := mustRead(t, filepath.Join(dir, "Foo.txt")); got != "new\n" {
			t.Errorf("Foo.txt = %q, want %q", got, "new\n")
		}
	} else {
		// Case-sensitive host: a real rename.
		if !strings.Contains(text, "moved: Foo.txt -> foo.txt") {
			t.Errorf("summary = %q, want moved: Foo.txt -> foo.txt", text)
		}
		if got := mustRead(t, filepath.Join(dir, "foo.txt")); got != "new\n" {
			t.Errorf("foo.txt = %q, want %q", got, "new\n")
		}
		if _, err := os.Stat(filepath.Join(dir, "Foo.txt")); !os.IsNotExist(err) {
			t.Errorf("Foo.txt still exists after case-only move (err = %v)", err)
		}
	}
}

// Issue 2: conflicting intra-patch sequences must fail pre-flight with zero
// disk mutations.
func TestPatchCumulativeConflictsFailPreflight(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, dir string)
		patch   []string
		wantErr []string
		verify  func(t *testing.T, dir string)
	}{
		{
			name:    "duplicate add",
			patch:   []string{"*** Begin Patch", "*** Add File: dup.txt", "+one", "*** Add File: dup.txt", "+two", "*** End Patch", ""},
			wantErr: []string{"dup.txt", "already exists"},
			verify: func(t *testing.T, dir string) {
				if _, err := os.Stat(filepath.Join(dir, "dup.txt")); !os.IsNotExist(err) {
					t.Errorf("dup.txt created despite pre-flight failure (err = %v)", err)
				}
			},
		},
		{
			name:  "add plus move to same destination",
			setup: func(t *testing.T, dir string) { mustWrite(t, filepath.Join(dir, "src.txt"), "src\n") },
			patch: []string{
				"*** Begin Patch",
				"*** Add File: dest.txt", "+from-add",
				"*** Update File: src.txt", "*** Move to: dest.txt",
				"@@", "-src", "+src-moved",
				"*** End Patch", "",
			},
			wantErr: []string{"destination already exists"},
			verify: func(t *testing.T, dir string) {
				if _, err := os.Stat(filepath.Join(dir, "dest.txt")); !os.IsNotExist(err) {
					t.Errorf("dest.txt created despite pre-flight failure (err = %v)", err)
				}
				if got := mustRead(t, filepath.Join(dir, "src.txt")); got != "src\n" {
					t.Errorf("src.txt = %q, want unchanged", got)
				}
			},
		},
		{
			name:    "delete of never-existing file",
			patch:   []string{"*** Begin Patch", "*** Add File: created.txt", "+should not appear", "*** Delete File: ghost.txt", "*** End Patch", ""},
			wantErr: []string{"ghost.txt", "does not exist"},
			verify: func(t *testing.T, dir string) {
				if _, err := os.Stat(filepath.Join(dir, "created.txt")); !os.IsNotExist(err) {
					t.Errorf("created.txt was created despite pre-flight failure (err = %v)", err)
				}
			},
		},
		{
			name:    "move from missing source",
			patch:   []string{"*** Begin Patch", "*** Add File: created.txt", "+should not appear", "*** Update File: missing.txt", "*** Move to: dest.txt", "@@", "-x", "+y", "*** End Patch", ""},
			wantErr: []string{"missing.txt", "does not exist"},
			verify: func(t *testing.T, dir string) {
				if _, err := os.Stat(filepath.Join(dir, "created.txt")); !os.IsNotExist(err) {
					t.Errorf("created.txt was created despite pre-flight failure (err = %v)", err)
				}
				if _, err := os.Stat(filepath.Join(dir, "dest.txt")); !os.IsNotExist(err) {
					t.Errorf("dest.txt was created despite pre-flight failure (err = %v)", err)
				}
			},
		},
		{
			name:  "update after delete",
			setup: func(t *testing.T, dir string) { mustWrite(t, filepath.Join(dir, "victim.txt"), "old\n") },
			patch: []string{
				"*** Begin Patch",
				"*** Delete File: victim.txt",
				"*** Update File: victim.txt",
				"@@", "-old", "+new",
				"*** End Patch", "",
			},
			wantErr: []string{"victim.txt", "does not exist"},
			verify: func(t *testing.T, dir string) {
				if got := mustRead(t, filepath.Join(dir, "victim.txt")); got != "old\n" {
					t.Errorf("victim.txt = %q, want unchanged after pre-flight failure", got)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			group, dir := newTestGroup(t, false)
			if tt.setup != nil {
				tt.setup(t, dir)
			}
			result := group.patch(testCtx, patchArgs{PatchText: strings.Join(tt.patch, "\n")})
			requireToolError(t, result, tt.wantErr...)
			if tt.verify != nil {
				tt.verify(t, dir)
			}
		})
	}
}

// Issue 2: valid sequential combinations validate against virtual state.
func TestPatchCumulativeSequencesAllowed(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, dir string)
		patch   []string
		summary []string
		verify  func(t *testing.T, dir string)
	}{
		{
			name:  "delete then add same path",
			setup: func(t *testing.T, dir string) { mustWrite(t, filepath.Join(dir, "same.txt"), "old\n") },
			patch: []string{
				"*** Begin Patch",
				"*** Delete File: same.txt",
				"*** Add File: same.txt", "+brand new",
				"*** End Patch", "",
			},
			summary: []string{"deleted: same.txt", "added: same.txt"},
			verify: func(t *testing.T, dir string) {
				if got := mustRead(t, filepath.Join(dir, "same.txt")); got != "brand new\n" {
					t.Errorf("same.txt = %q, want brand new", got)
				}
			},
		},
		{
			name: "add then update added file",
			patch: []string{
				"*** Begin Patch",
				"*** Add File: fresh.txt", "+alpha", "+beta",
				"*** Update File: fresh.txt",
				"@@", " alpha", "-beta", "+beta2",
				"*** End Patch", "",
			},
			summary: []string{"added: fresh.txt", "updated: fresh.txt"},
			verify: func(t *testing.T, dir string) {
				if got := mustRead(t, filepath.Join(dir, "fresh.txt")); got != "alpha\nbeta2\n" {
					t.Errorf("fresh.txt = %q, want alpha/beta2", got)
				}
			},
		},
		{
			name:  "update then delete same path",
			setup: func(t *testing.T, dir string) { mustWrite(t, filepath.Join(dir, "gone.txt"), "one\n") },
			patch: []string{
				"*** Begin Patch",
				"*** Update File: gone.txt",
				"@@", "-one", "+two",
				"*** Delete File: gone.txt",
				"*** End Patch", "",
			},
			summary: []string{"updated: gone.txt", "deleted: gone.txt"},
			verify: func(t *testing.T, dir string) {
				if _, err := os.Stat(filepath.Join(dir, "gone.txt")); !os.IsNotExist(err) {
					t.Errorf("gone.txt still exists (err = %v)", err)
				}
			},
		},
		{
			name: "add then move then update destination",
			patch: []string{
				"*** Begin Patch",
				"*** Add File: created.txt", "+hello",
				"*** Update File: created.txt", "*** Move to: moved.txt",
				"@@", "-hello", "+hello moved",
				"*** Update File: moved.txt",
				"@@", "-hello moved", "+hello final",
				"*** End Patch", "",
			},
			summary: []string{"added: created.txt", "moved: created.txt -> moved.txt", "updated: moved.txt"},
			verify: func(t *testing.T, dir string) {
				if got := mustRead(t, filepath.Join(dir, "moved.txt")); got != "hello final\n" {
					t.Errorf("moved.txt = %q, want hello final", got)
				}
				if _, err := os.Stat(filepath.Join(dir, "created.txt")); !os.IsNotExist(err) {
					t.Errorf("created.txt still exists after move (err = %v)", err)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			group, dir := newTestGroup(t, false)
			if tt.setup != nil {
				tt.setup(t, dir)
			}
			text := requireNoToolError(t, group.patch(testCtx, patchArgs{PatchText: strings.Join(tt.patch, "\n")}))
			for _, want := range tt.summary {
				if !strings.Contains(text, want) {
					t.Errorf("summary missing %q:\n%s", want, text)
				}
			}
			tt.verify(t, dir)
		})
	}
}
