//go:build windows

package terminal

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
)

const windowsDrainGrace = 2 * time.Second

// windowsProcess is a pipe-backed shell. Windows has no usable PTY through
// creack/pty, so stdin/stdout/stderr are ordinary pipes. Resize is recorded in
// the process and session state but has no terminal to apply itself to.
type windowsProcess struct {
	cmd *exec.Cmd
	in  *os.File // shell stdin (we write)
	out *os.File // shell stdout+stderr (we read)

	writeMu  sync.Mutex
	stateMu  sync.Mutex
	cols     uint16
	rows     uint16
	exitCode int
}

func newProcess(shellBin, dir string, cols, rows uint16, env []string) (process, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return nil, err
	}

	cmd := exec.Command(shellBin)
	cmd.Dir = dir
	cmd.Env = withTermEnv(env)
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = outW
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    true,
	}

	if err := cmd.Start(); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		return nil, err
	}
	// The child owns these ends now.
	_ = inR.Close()
	_ = outW.Close()

	return &windowsProcess{
		cmd:  cmd,
		in:   inW,
		out:  outR,
		cols: cols,
		rows: rows,
	}, nil
}

func (p *windowsProcess) Read(buf []byte) (int, error) { return p.out.Read(buf) }

func (p *windowsProcess) Write(buf []byte) (int, error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.in.Write(buf)
}

func (p *windowsProcess) Resize(cols, rows uint16) error {
	p.stateMu.Lock()
	p.cols = cols
	p.rows = rows
	p.stateMu.Unlock()
	return nil
}

// Signal terminates the shell and its descendants with taskkill /T, falling
// back to Process.Kill for the direct child.
func (p *windowsProcess) Signal() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	pid := p.cmd.Process.Pid
	taskkillErr := runTaskkill(pid)
	killErr := p.cmd.Process.Kill()
	if taskkillErr == nil || killErr == nil || errors.Is(killErr, os.ErrProcessDone) {
		return nil
	}
	return fmt.Errorf("terminate process tree %d: taskkill: %v; kill: %w", pid, taskkillErr, killErr)
}

func (p *windowsProcess) Wait() error {
	err := p.cmd.Wait()
	if state := p.cmd.ProcessState; state != nil {
		p.exitCode = state.ExitCode()
	} else {
		p.exitCode = -1
	}
	return err
}

func (p *windowsProcess) ExitCode() int { return p.exitCode }

func (p *windowsProcess) PID() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// LiveCwd is unsupported on Windows (no /proc equivalent worth using);
// the start directory is reported instead.
func (p *windowsProcess) LiveCwd() string { return "" }

// Finish waits briefly for the reader to drain the pipe after process exit,
// then closes the read end to unblock it. A descendant may inherit the write
// end, so the timeout is required for killed trees.
func (p *windowsProcess) Finish(readDone <-chan struct{}) {
	select {
	case <-readDone:
	case <-time.After(windowsDrainGrace):
	}
	_ = p.out.Close()
	<-readDone
}

func (p *windowsProcess) Close() error {
	var errs []error
	for _, f := range []*os.File{p.in, p.out} {
		if f == nil {
			continue
		}
		if err := f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func withTermEnv(env []string) []string {
	for _, entry := range env {
		if len(entry) >= 5 && entry[:5] == "TERM=" {
			return env
		}
	}
	return append(env, "TERM=xterm-256color")
}

func runTaskkill(pid int) error {
	path, err := exec.LookPath("taskkill")
	if err != nil {
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		path = filepath.Join(root, "System32", "taskkill.exe")
	}
	cmd := exec.Command(path, "/PID", strconv.Itoa(pid), "/T", "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}
