//go:build windows

package shell

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

// configureProcessGroup creates a new process group for the command. Windows
// has no Unix-style process groups, so killing the tree is done with taskkill
// /T in signalProcessTree.
func configureProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP
	cmd.SysProcAttr.HideWindow = true
}

// signalProcessTree terminates the command and its descendants. taskkill /T
// walks the Windows process tree (including the WSL host processes that back a
// bash.exe shim); Process.Kill is the fallback for the direct child.
//
// Windows has no SIGTERM equivalent for arbitrary console processes, so both
// the TERM and KILL requests use a forced tree termination.
func signalProcessTree(cmd *exec.Cmd, _ treeSignal) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}

	pid := cmd.Process.Pid
	taskkillErr := runTaskkill(pid)
	killErr := cmd.Process.Kill()

	if taskkillErr == nil || killErr == nil {
		return nil
	}
	if errors.Is(killErr, os.ErrProcessDone) {
		return nil
	}
	return fmt.Errorf("terminate process tree %d: taskkill: %v; kill: %w", pid, taskkillErr, killErr)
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
