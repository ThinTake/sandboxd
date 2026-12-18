//go:build !windows

package terminal

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// unixProcess is a real PTY-backed shell.
type unixProcess struct {
	master *os.File
	cmd    *exec.Cmd

	writeMu  sync.Mutex
	exitCode int
}

func newProcess(shellBin, dir string, cols, rows uint16, env []string) (process, error) {
	cmd := exec.Command(shellBin)
	cmd.Dir = dir
	cmd.Env = withTermEnv(env)

	master, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return nil, err
	}
	return &unixProcess{master: master, cmd: cmd}, nil
}

func (p *unixProcess) Read(buf []byte) (int, error) { return p.master.Read(buf) }

func (p *unixProcess) Write(buf []byte) (int, error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.master.Write(buf)
}

func (p *unixProcess) Resize(cols, rows uint16) error {
	return pty.Setsize(p.master, &pty.Winsize{Cols: cols, Rows: rows})
}

// Signal kills the shell's process group. pty.StartWithSize makes the child a
// session leader (Setsid), so its process group ID equals its PID.
func (p *unixProcess) Signal() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	if killErr := p.cmd.Process.Kill(); killErr == nil || errors.Is(killErr, os.ErrProcessDone) {
		return nil
	}
	return err
}

func (p *unixProcess) Wait() error {
	err := p.cmd.Wait()
	if state := p.cmd.ProcessState; state != nil {
		p.exitCode = state.ExitCode()
	} else {
		p.exitCode = -1
	}
	return err
}

func (p *unixProcess) ExitCode() int { return p.exitCode }

func (p *unixProcess) PID() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// LiveCwd reads the shell's current directory from /proc (Linux). Other
// Unixes have no /proc, so readlink fails and the caller falls back to the
// start directory.
func (p *unixProcess) LiveCwd() string {
	if p.cmd == nil || p.cmd.Process == nil {
		return ""
	}
	dir, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", p.cmd.Process.Pid))
	if err != nil {
		return ""
	}
	// A deleted directory reads back with a " (deleted)" suffix.
	return strings.TrimSuffix(dir, " (deleted)")
}

// Finish gives the reader a short window to drain the final bytes (the master
// returns EIO once the last slave fd closes), then closes the master to unblock
// a reader that is still parked in Read, for example because a grandchild kept
// the slave side open.
func (p *unixProcess) Finish(readDone <-chan struct{}) {
	select {
	case <-readDone:
	case <-time.After(500 * time.Millisecond):
	}
	_ = p.master.Close()
	<-readDone
}

func (p *unixProcess) Close() error { return p.master.Close() }

func withTermEnv(env []string) []string {
	for _, entry := range env {
		if strings.HasPrefix(entry, "TERM=") {
			return env
		}
	}
	return append(env, "TERM=xterm-256color")
}
