package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestInstallToolchainInvalidName(t *testing.T) {
	group, _ := newTestShellGroup(t)
	result := group.installToolchain(context.Background(), installToolchainArgs{Name: "python"})
	requireToolError(t, result, "unknown toolchain", "bun, go, node, rust")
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

func TestStartToolchainInstallUnknownAndAlready(t *testing.T) {
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "go"), []byte("#!/bin/sh\necho 'go version go1.25.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	group, _ := newTestShellGroup(t, func(o *Options) { o.ScriptsDir = t.TempDir() })
	t.Setenv("PATH", binDir)

	if _, err := group.StartToolchainInstall("python", ""); !errors.Is(err, ErrToolchainUnknown) {
		t.Fatalf("unknown toolchain err = %v, want ErrToolchainUnknown", err)
	}
	got, err := group.StartToolchainInstall("go", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "already_installed" || got.BinaryPath == "" {
		t.Fatalf("result = %+v, want already_installed with path", got)
	}
	statuses := group.ToolchainStatuses()
	if len(statuses) != 4 {
		t.Fatalf("statuses = %d entries, want 4", len(statuses))
	}
	for _, st := range statuses {
		if st.Name == "go" && !st.Installed {
			t.Fatalf("go status = %+v, want installed", st)
		}
		if st.Name == "go" && runtime.GOOS != "windows" && !strings.Contains(st.Version, "go1.25.0") {
			t.Fatalf("go status = %+v, want probed version", st)
		}
	}
}

func TestStartToolchainInstallAsyncRunsScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("script-run path requires a POSIX host; verified in Docker")
	}
	binDir := t.TempDir()
	scriptsDir := t.TempDir()
	tool := filepath.ToSlash(filepath.Join(binDir, "rustc"))
	script := "#!/bin/sh\n" +
		"printf '#!/bin/sh\\necho fake-rustc-1.0\\n' > '" + tool + "'\n" +
		"chmod +x '" + tool + "' 2>/dev/null || true\n" +
		"echo installing-rust\n" +
		"echo installed-ok\n"
	if err := os.WriteFile(filepath.Join(scriptsDir, "install-rust.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	group, _ := newTestShellGroup(t, func(o *Options) { o.ScriptsDir = scriptsDir })
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")

	got, err := group.StartToolchainInstall("rust", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || got.JobID == "" {
		t.Fatalf("result = %+v, want running with job id", got)
	}
	if _, err := group.StartToolchainInstall("rust", ""); !errors.Is(err, ErrInstallInProgress) {
		t.Fatalf("second start err = %v, want ErrInstallInProgress", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	var status InstallJobStatus
	for time.Now().Before(deadline) {
		var ok bool
		status, ok = group.InstallJobStatus(got.JobID)
		if !ok {
			t.Fatal("install job not found by id")
		}
		if !status.Running {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if status.Running {
		t.Fatal("install job still running after deadline")
	}
	if status.ExitCode != 0 || !strings.Contains(status.Tail, "installed-ok") {
		t.Fatalf("job status = %+v, want exit 0 with installer tail", status)
	}
	if _, ok := group.InstallJobStatus("no-such-job"); ok {
		t.Error("unknown job id reported found")
	}
}

func TestStartToolchainInstallVersionValidationAndPin(t *testing.T) {
	group, _ := newTestShellGroup(t)
	for _, tc := range []struct{ name, version string }{
		{"go", "../evil"},
		{"go", "1.x"},
		{"node", "22"},
		{"rust", "-nightly"},
		{"rust", "a/b"},
		{"bun", "1.2"},
		{"bun", "../evil"},
	} {
		if _, err := group.StartToolchainInstall(tc.name, tc.version); !errors.Is(err, ErrToolchainVersionInvalid) {
			t.Errorf("StartToolchainInstall(%q, %q) err = %v, want ErrToolchainVersionInvalid", tc.name, tc.version, err)
		}
	}
	if runtime.GOOS == "windows" {
		t.Skip("script-run path requires a POSIX host; verified in Docker")
	}
	binDir := t.TempDir()
	scriptsDir := t.TempDir()
	tool := filepath.ToSlash(filepath.Join(binDir, "go"))
	script := "#!/bin/sh\n" +
		"echo pinned-go-version=$GO_VERSION force=$FORCE\n" +
		"printf '#!/bin/sh\\necho go version go%s\\n' \"$GO_VERSION\" > '" + tool + "'\n" +
		"chmod +x '" + tool + "' 2>/dev/null || true\n"
	if err := os.WriteFile(filepath.Join(scriptsDir, "install-go.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	group2, _ := newTestShellGroup(t, func(o *Options) { o.ScriptsDir = scriptsDir })
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")

	got, err := group2.StartToolchainInstall("go", "1.99.0")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	var status InstallJobStatus
	for time.Now().Before(deadline) {
		status, _ = group2.InstallJobStatus(got.JobID)
		if !status.Running {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if status.ExitCode != 0 || !strings.Contains(status.Tail, "pinned-go-version=1.99.0") || !strings.Contains(status.Tail, "force=1") {
		t.Fatalf("job status = %+v, want exit 0 with pinned env in tail", status)
	}
	for _, st := range group2.ToolchainStatuses() {
		if st.Name == "go" && (!st.Installed || !strings.Contains(st.Version, "1.99.0")) {
			t.Fatalf("go status = %+v, want installed 1.99.0", st)
		}
	}
}

func TestUninstallToolchainManagedRust(t *testing.T) {
	home := t.TempDir()
	cargoHome := filepath.Join(home, ".cargo")
	rustupHome := filepath.Join(home, ".rustup")
	binDir := filepath.Join(cargoHome, "bin")
	for _, dir := range []string{binDir, rustupHome} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(binDir, "rustc"), []byte("#!/bin/sh\necho fake-rustc\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rustupHome, "marker"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	group, _ := newTestShellGroup(t, func(o *Options) { o.ScriptsDir = t.TempDir() })
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CARGO_HOME", cargoHome)
	t.Setenv("RUSTUP_HOME", rustupHome)
	t.Setenv("PATH", binDir)

	for _, st := range group.ToolchainStatuses() {
		if st.Name == "rust" && (!st.Installed || !st.Managed) {
			t.Fatalf("rust status = %+v, want installed+managed", st)
		}
	}
	if _, err := group.UninstallToolchain("python"); !errors.Is(err, ErrToolchainUnknown) {
		t.Fatalf("unknown uninstall err = %v, want ErrToolchainUnknown", err)
	}
	got, err := group.UninstallToolchain("rust")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "uninstalled" || len(got.Removed) != 2 {
		t.Fatalf("uninstall = %+v, want uninstalled with 2 removed paths", got)
	}
	for _, dir := range []string{cargoHome, rustupHome} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("managed dir %s still exists after uninstall (err=%v)", dir, err)
		}
	}
	if _, err := group.UninstallToolchain("rust"); !errors.Is(err, ErrToolchainNotManaged) {
		t.Fatalf("second uninstall err = %v, want ErrToolchainNotManaged", err)
	}
}

func TestUninstallToolchainRefusesUnmanaged(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	goBin := filepath.Join(binDir, "go")
	if err := os.WriteFile(goBin, []byte("#!/bin/sh\necho fake go\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	group, _ := newTestShellGroup(t, func(o *Options) { o.ScriptsDir = t.TempDir() })
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", binDir)

	if _, err := group.UninstallToolchain("go"); !errors.Is(err, ErrToolchainNotManaged) {
		t.Fatalf("unmanaged uninstall err = %v, want ErrToolchainNotManaged", err)
	}
	if _, err := os.Stat(goBin); err != nil {
		t.Fatalf("unmanaged binary was deleted: %v", err)
	}
}
