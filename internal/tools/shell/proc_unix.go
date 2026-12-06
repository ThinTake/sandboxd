//go:build !windows

package shell

import (
	"errors"
	"os/exec"
	"syscall"
)

// configureProcessGroup puts the command in its own process group so the shell
// and every descendant can be signalled together.
func configureProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// signalProcessTree signals the command's process group. A missing group
// (ESRCH) means everything already exited, which is not an error.
func signalProcessTree(cmd *exec.Cmd, sig treeSignal) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}

	unixSig := syscall.SIGTERM
	if sig == signalKill {
		unixSig = syscall.SIGKILL
	}

	pgid := cmd.Process.Pid
	err := syscall.Kill(-pgid, unixSig)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}

	// Fall back to signalling just the direct child when group signalling is
	// unavailable (for example an unusual platform configuration).
	if fallbackErr := cmd.Process.Signal(unixSig); fallbackErr == nil {
		return nil
	}
	return err
}
