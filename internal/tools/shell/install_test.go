package shell

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInstallToolchainInvalidName(t *testing.T) {
	group, _ := newTestShellGroup(t)
	result := group.installToolchain(context.Background(), installToolchainArgs{Name: "python"})
	requireToolError(t, result, "unknown toolchain", "go, node, rust")
}

func TestInstallToolchainMissingScript(t *testing.T) {
	// PATH without go: the already-installed fast path must not fire,
	// so the missing-script error is what surfaces. The group is
	// built first (it resolves bash via the real PATH); the Manager
	// reads env per-spawn, so narrowing PATH afterwards is fine.
	group, _ := newTestShellGroup(t, func(o *Options) {
		o.ScriptsDir = t.TempDir()
	})
	t.Setenv("PATH", t.TempDir())

	result := group.installToolchain(context.Background(), installToolchainArgs{Name: "go"})
	requireToolError(t, result, "install-go.sh")
}

func TestInstallToolchainAlreadyInstalled(t *testing.T) {
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "go"), []byte("#!/bin/sh\necho fake go\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	group, _ := newTestShellGroup(t, func(o *Options) {
		o.ScriptsDir = t.TempDir() // no script: proves the fast path runs first
	})
	t.Setenv("PATH", binDir)

	result := group.installToolchain(context.Background(), installToolchainArgs{Name: "go"})
	got := decodeResult[installResult](t, result)
	if got.Status != "already_installed" || got.Name != "go" {
		t.Fatalf("result = %+v, want already_installed go", got)
	}
	if got.BinaryPath == "" || filepath.Dir(got.BinaryPath) != binDir {
		t.Fatalf("binary_path = %q, want inside %q", got.BinaryPath, binDir)
	}
}

// TestInstallToolchainRunsScript exercises the real install path with
// a fake rust installer. PATH is restricted to the fake bin dir (plus
// the standard coreutils dirs on Unix, for chmod) so no host rustc
// can trip the already-installed fast path. The script path is
// embedded slash-normalised so bash on Windows accepts it; the fake
// script uses only builtins plus a best-effort chmod (Windows lookup
// does not require the executable bit).
func TestInstallToolchainRunsScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		// The installer script path is a host path; on a Windows dev
		// host `bash` is typically WSL (or Git Bash), neither of
		// which reliably resolves the other's paths. This path is
		// exercised live in the Linux container instead.
		t.Skip("script-run path requires a POSIX host; verified in Docker")
	}
	binDir := t.TempDir()
	scriptsDir := t.TempDir()
	tool := filepath.ToSlash(filepath.Join(binDir, "rustc"))
	script := "#!/bin/sh\n" +
		"printf '#!/bin/sh\\necho fake-rustc-1.0\\n' > '" + tool + "'\n" +
		"chmod +x '" + tool + "' 2>/dev/null || true\n" +
		"echo installed-ok\n"
	if err := os.WriteFile(filepath.Join(scriptsDir, "install-rust.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// Group first: newTestShellGroup resolves bash via the real PATH
	// and captures its absolute path, so narrowing PATH afterwards
	// does not affect spawning.
	group, _ := newTestShellGroup(t, func(o *Options) {
		o.ScriptsDir = scriptsDir
	})
	fakePath := binDir
	if runtime.GOOS != "windows" {
		fakePath += string(os.PathListSeparator) + "/usr/bin:/bin"
	}
	t.Setenv("PATH", fakePath)

	result := group.installToolchain(context.Background(), installToolchainArgs{Name: "rust"})
	got := decodeResult[installResult](t, result)
	if got.Status != "installed" || got.Name != "rust" {
		t.Fatalf("result = %+v, want installed rust", got)
	}
	if !strings.Contains(got.Output, "installed-ok") {
		t.Fatalf("output = %q, want installer output tail", got.Output)
	}
	if _, err := os.Stat(filepath.Join(binDir, "rustc")); err != nil {
		t.Fatalf("fake rustc binary not created: %v", err)
	}
}
