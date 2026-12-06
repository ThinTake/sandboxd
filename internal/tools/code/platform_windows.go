//go:build windows

package code

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// scriptArg returns the path passed to an interpreter. A WSL bash.exe cannot
// open Windows drive paths, so translate them to their /mnt/<drive> form. Native
// Windows interpreters (python3.exe, node.exe, go.exe, rustc.exe) keep the
// Windows path.
func scriptArg(runtimePath, scriptPath string) string {
	if isWSLBash(runtimePath) {
		return windowsPathToWSL(scriptPath)
	}
	return scriptPath
}

func isWSLBash(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	if base != "bash.exe" && base != "wsl.exe" {
		return false
	}
	slashed := strings.ToLower(filepath.ToSlash(path))
	return strings.Contains(slashed, "/system32/") || strings.Contains(slashed, "/windowsapps/")
}

// configureProcessGroup creates a new process group for the command. Windows
// has no Unix-style process groups, so killing the tree is done with taskkill
// /T in killProcessTree.
func configureProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP
	cmd.SysProcAttr.HideWindow = true
}

// killProcessTree terminates the command and its descendants. taskkill /T
// walks the Windows process tree; Process.Kill is the fallback for the
// direct child.
func killProcessTree(cmd *exec.Cmd) error {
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

func windowsPathToWSL(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	volume := filepath.VolumeName(abs)
	if volume == "" {
		return filepath.ToSlash(abs)
	}
	rest := strings.TrimPrefix(abs, volume)
	rest = strings.ReplaceAll(rest, `\`, "/")
	drive := strings.ToLower(strings.TrimSuffix(volume, ":"))
	return "/mnt/" + drive + rest
}
