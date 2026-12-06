//go:build !windows

package code

import (
	"errors"
	"os/exec"
	"syscall"
)

// scriptArg returns the path passed to an interpreter. Unix paths need no
// translation.
func scriptArg(_, scriptPath string) string { return scriptPath }

// configureProcessGroup puts the command in its own process group so the
// snippet and every descendant (e.g. `go run`'s compiled child) can be
// signalled together on timeout.
func configureProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// killProcessTree SIGKILLs the command's whole process group. A missing
// group (ESRCH) means everything already exited, which is not an error.
func killProcessTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	if fallbackErr := cmd.Process.Kill(); fallbackErr == nil {
		return nil
	}
	return err
}
