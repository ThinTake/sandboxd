package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symlinks on this host: %v", err)
	}
}

// setupSymlinkWorkspace builds a workspace containing a real file, an
// internal symlink to it, and a symlink to a file outside the workspace.
func setupSymlinkWorkspace(t *testing.T) (*Group, string) {
	t.Helper()
	group, dir := newTestGroup(t, false)
	outside := t.TempDir()
	mustWrite(t, filepath.Join(outside, "secret.txt"), "outside-only-needle\n")
	mustWrite(t, filepath.Join(dir, "real.txt"), "internal-needle\n")
	mustSymlink(t, filepath.Join(outside, "secret.txt"), filepath.Join(dir, "outside-link.txt"))
	mustSymlink(t, filepath.Join(dir, "real.txt"), filepath.Join(dir, "internal-link.txt"))
	return group, dir
}

// Issue 4: grep fallback must not read symlinks escaping the workspace when
// external paths are disallowed; internal symlinks keep working.
func TestGrepFallbackSkipsOutsideSymlinkWhenDisallowed(t *testing.T) {
	group, dir := setupSymlinkWorkspace(t)

	outsideMatches, _, err := grepFallbackWithGuard(testCtx, group.guard, dir, true,
		grepArgs{Pattern: "outside-only-needle", CaseSensitive: true}, 100)
	if err != nil {
		t.Fatalf("grepFallbackWithGuard(outside) error = %v", err)
	}
	if len(outsideMatches) != 0 {
		t.Fatalf("grepFallbackWithGuard matched outside symlink: %+v, want none", outsideMatches)
	}

	internalMatches, _, err := grepFallbackWithGuard(testCtx, group.guard, dir, true,
		grepArgs{Pattern: "internal-needle", CaseSensitive: true}, 100)
	if err != nil {
		t.Fatalf("grepFallbackWithGuard(internal) error = %v", err)
	}
	foundInternalLink := false
	for _, m := range internalMatches {
		if filepath.Base(m.path) == "internal-link.txt" {
			foundInternalLink = true
		}
	}
	if !foundInternalLink {
		t.Fatalf("grepFallbackWithGuard did not search internal symlink: %+v", internalMatches)
	}

	// Allowed-external guard: the outside symlink is searched.
	allowed := NewGroup(dir, true)
	allowedMatches, _, err := grepFallbackWithGuard(testCtx, allowed.guard, dir, true,
		grepArgs{Pattern: "outside-only-needle", CaseSensitive: true}, 100)
	if err != nil {
		t.Fatalf("grepFallbackWithGuard(allowed) error = %v", err)
	}
	if len(allowedMatches) == 0 {
		t.Fatal("grepFallbackWithGuard with external allowed found no outside-symlink match, want one")
	}
}

// Issue 4: the grep tool (ripgrep --no-follow when present, guarded fallback
// otherwise) must not surface outside-only content when disallowed.
func TestGrepToolSkipsOutsideSymlinkWhenDisallowed(t *testing.T) {
	group, _ := setupSymlinkWorkspace(t)

	text := requireNoToolError(t, group.grep(testCtx, grepArgs{
		Pattern: "outside-only-needle", CaseSensitive: true,
	}))
	if !strings.Contains(text, "No matches found") {
		t.Fatalf("grep(outside) = %q, want no matches", text)
	}

	text = requireNoToolError(t, group.grep(testCtx, grepArgs{
		Pattern: "internal-needle", CaseSensitive: true,
	}))
	if !strings.Contains(text, "internal-needle") {
		t.Fatalf("grep(internal) = %q, want internal-needle match", text)
	}
}

// Issue 4: glob must exclude outside-pointing symlinks when disallowed and
// include them (plus internal symlinks) when allowed.
func TestGlobSkipsOutsideSymlinkWhenDisallowed(t *testing.T) {
	group, dir := setupSymlinkWorkspace(t)

	disallowed := globSet(requireNoToolError(t, group.glob(testCtx, globArgs{Pattern: "**/*.txt"})))
	if disallowed["outside-link.txt"] {
		t.Error("glob(disallowed) listed outside-link.txt, want excluded")
	}
	for _, want := range []string{"real.txt", "internal-link.txt"} {
		if !disallowed[want] {
			t.Errorf("glob(disallowed) missing %q, got %v", want, disallowed)
		}
	}

	allowedGroup := NewGroup(dir, true)
	allowed := globSet(requireNoToolError(t, allowedGroup.glob(testCtx, globArgs{Pattern: "**/*.txt"})))
	if !allowed["outside-link.txt"] {
		t.Error("glob(allowed) missing outside-link.txt, want included")
	}
}
