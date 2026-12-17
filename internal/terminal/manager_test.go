package terminal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const testTimeout = 20 * time.Second

func testShellBin(t *testing.T) string {
	t.Helper()
	if shell := os.Getenv("SANDBOX_TEST_SHELL"); shell != "" {
		return shell
	}
	if runtime.GOOS == "windows" {
		// Prefer Git Bash: it is a native Windows process tree, so tests do
		// not depend on the WSL service and its taskkill cleanup is complete.
		for _, candidate := range []string{
			`C:\Program Files\Git\bin\bash.exe`,
			`C:\Program Files\Git\usr\bin\bash.exe`,
		} {
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
	} else if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	if shell, err := exec.LookPath("bash"); err == nil {
		return shell
	}
	t.Skip("bash is not available on this host")
	return ""
}

func newTestManager(t *testing.T, maxTabs int) *Manager {
	t.Helper()
	workspace := t.TempDir()
	manager := NewManager(Options{
		ShellBin:     testShellBin(t),
		WorkspaceDir: workspace,
		MaxTabs:      maxTabs,
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := manager.Shutdown(ctx); err != nil {
			t.Logf("manager shutdown: %v", err)
		}
	})
	return manager
}

func waitForOutput(t *testing.T, sub *Subscription, needle string) string {
	t.Helper()
	var collected strings.Builder
	deadline := time.NewTimer(testTimeout)
	defer deadline.Stop()
	for {
		select {
		case chunk, open := <-sub.C():
			if !open {
				t.Fatalf("subscription closed while waiting for %q; output so far: %q", needle, collected.String())
			}
			collected.Write(chunk)
			if strings.Contains(collected.String(), needle) {
				return collected.String()
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for %q; output so far: %q", needle, collected.String())
		}
	}
}

func TestManagerStartListRenameDelete(t *testing.T) {
	manager := newTestManager(t, 3)

	first, err := manager.Start("", "")
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if first.Info().Status != StatusRunning {
		t.Fatalf("status = %q, want running", first.Info().Status)
	}
	if first.Info().Cwd != manager.guard.Workspace() {
		t.Fatalf("cwd = %q, want workspace %q", first.Info().Cwd, manager.guard.Workspace())
	}

	buildDir := filepath.Join(manager.guard.Workspace(), "build")
	if err := os.Mkdir(buildDir, 0o755); err != nil {
		t.Fatal(err)
	}
	second, err := manager.Start("build shell", buildDir)
	if err != nil {
		t.Fatalf("Start(second) error = %v", err)
	}
	if second.Info().Title != "build shell" {
		t.Fatalf("title = %q, want build shell", second.Info().Title)
	}

	infos := manager.List()
	if len(infos) != 2 {
		t.Fatalf("List() len = %d, want 2", len(infos))
	}

	renamed, err := manager.Rename(first.ID, "renamed")
	if err != nil {
		t.Fatalf("Rename() error = %v", err)
	}
	if renamed.Title != "renamed" {
		t.Fatalf("renamed title = %q", renamed.Title)
	}

	sub, _ := first.Subscribe()
	base := 800000 + int(time.Now().UnixNano()%10000)
	marker := fmt.Sprintf("manager-marker-%d", base+1)
	command := fmt.Sprintf("printf 'manager-marker-%%s\\n' \"$((%d+1))\"\n", base)
	if _, err := first.Write([]byte(command)); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	waitForOutput(t, sub, marker)
	sub.Close()

	if err := manager.Delete(first.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, ok := manager.Get(first.ID); ok {
		t.Fatal("Get() after delete = true, want false")
	}
	if got := first.Info().Status; got != StatusExited {
		t.Fatalf("deleted session status = %q, want exited", got)
	}
	if len(manager.List()) != 1 {
		t.Fatalf("List() after delete = %d, want 1", len(manager.List()))
	}

	if err := manager.Delete("does-not-exist"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete(unknown) error = %v, want ErrNotFound", err)
	}
	if _, err := manager.Rename("does-not-exist", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Rename(unknown) error = %v, want ErrNotFound", err)
	}
}

// Live cwd tracking only works where /proc exists (Linux); elsewhere
// Info().Cwd stays at the start directory.
func TestManagerInfoReflectsCd(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("live cwd requires /proc (linux)")
	}
	manager := newTestManager(t, 1)
	subdir := filepath.Join(manager.guard.Workspace(), "sub")
	if err := os.Mkdir(subdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(subdir); err == nil {
		subdir = resolved
	}
	session, err := manager.Start("", "")
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer manager.Delete(session.ID)

	if _, err := session.Write([]byte("cd -- '" + subdir + "'\n")); err != nil {
		t.Fatalf("Write(cd) error = %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if got := session.Info().Cwd; got == subdir {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("cwd after cd = %q, want %q", session.Info().Cwd, subdir)
}

func TestManagerTabLimit(t *testing.T) {
	manager := newTestManager(t, 2)

	first, err := manager.Start("", "")
	if err != nil {
		t.Fatalf("Start(first) error = %v", err)
	}
	if _, err := manager.Start("", ""); err != nil {
		t.Fatalf("Start(second) error = %v", err)
	}
	if _, err := manager.Start("", ""); !errors.Is(err, ErrTabLimit) {
		t.Fatalf("Start(over cap) error = %v, want ErrTabLimit", err)
	}

	if err := manager.Delete(first.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := manager.Start("replacement", ""); err != nil {
		t.Fatalf("Start(after delete) error = %v", err)
	}
}

func TestManagerCwdValidation(t *testing.T) {
	workspace := t.TempDir()
	manager := NewManager(Options{
		ShellBin:           testShellBin(t),
		WorkspaceDir:       workspace,
		AllowExternalPaths: false,
		MaxTabs:            2,
	})
	t.Cleanup(func() { _ = manager.Shutdown(context.Background()) })

	outside := t.TempDir()
	if _, err := manager.Start("", outside); !errors.Is(err, ErrInvalidCwd) {
		t.Fatalf("Start(outside cwd) error = %v, want ErrInvalidCwd", err)
	}

	file := filepath.Join(workspace, "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start("", file); !errors.Is(err, ErrInvalidCwd) {
		t.Fatalf("Start(file cwd) error = %v, want ErrInvalidCwd", err)
	}
}

func TestManagerScrollbackSurvivesDisconnect(t *testing.T) {
	manager := newTestManager(t, 2)
	session, err := manager.Start("", "")
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer manager.Delete(session.ID)

	base := 810000 + int(time.Now().UnixNano()%10000)
	marker := fmt.Sprintf("scrollback-%d", base+1)
	first, _ := session.Subscribe()
	if _, err := session.Write([]byte(fmt.Sprintf("printf 'scrollback-%%s\\n' \"$((%d+1))\"\n", base))); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	waitForOutput(t, first, marker)
	first.Close() // simulate a websocket disconnect

	// The shell must still be running and its recent output must replay.
	second, scrollback := session.Subscribe()
	defer second.Close()
	if !strings.Contains(string(scrollback), marker) {
		t.Fatalf("scrollback = %q, want marker %q", scrollback, marker)
	}
	if session.Info().Status != StatusRunning {
		t.Fatalf("status after disconnect = %q, want running", session.Info().Status)
	}

	next := fmt.Sprintf("after-reconnect-%d", base+2)
	if _, err := session.Write([]byte(fmt.Sprintf("printf 'after-reconnect-%%s\\n' \"$((%d+2))\"\n", base))); err != nil {
		t.Fatalf("Write(after reconnect) error = %v", err)
	}
	waitForOutput(t, second, next)
}

func TestManagerResizeState(t *testing.T) {
	manager := newTestManager(t, 1)
	session, err := manager.Start("", "")
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer manager.Delete(session.ID)

	if err := session.Resize(132, 43); err != nil {
		t.Fatalf("Resize() error = %v", err)
	}
	info := session.Info()
	if info.Cols != 132 || info.Rows != 43 {
		t.Fatalf("size = %dx%d, want 132x43", info.Cols, info.Rows)
	}
}

func TestManagerShutdownKillsSessions(t *testing.T) {
	workspace := t.TempDir()
	manager := NewManager(Options{
		ShellBin:     testShellBin(t),
		WorkspaceDir: workspace,
		MaxTabs:      3,
	})
	first, err := manager.Start("", "")
	if err != nil {
		t.Fatalf("Start(first) error = %v", err)
	}
	second, err := manager.Start("", "")
	if err != nil {
		t.Fatalf("Start(second) error = %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := manager.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	for _, session := range []*Session{first, second} {
		if got := session.Info().Status; got != StatusExited {
			t.Errorf("session %s status = %q, want exited", session.ID, got)
		}
		select {
		case <-session.Done():
		case <-time.After(testTimeout):
			t.Errorf("session %s did not settle", session.ID)
		}
	}
}

func TestRingBufferKeepsMostRecentBytes(t *testing.T) {
	ring := newRingBuffer(10)
	ring.Write([]byte("0123456789"))
	ring.Write([]byte("abc"))
	if got := string(ring.Bytes()); got != "3456789abc" {
		t.Fatalf("ring = %q, want %q", got, "3456789abc")
	}
	ring.Write([]byte("0123456789ABCDEF"))
	if got := string(ring.Bytes()); got != "6789ABCDEF" {
		t.Fatalf("ring after oversized write = %q, want %q", got, "6789ABCDEF")
	}
}
