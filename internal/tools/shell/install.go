package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ThinTake/sandboxd/internal/agentenv"
)

// DefaultScriptsDir is where the Docker image installs the toolchain
// installer scripts (see docker/installers/). The install_toolchain
// tool runs one of these scripts by name; there is no way for a caller
// to supply an arbitrary script path.
const DefaultScriptsDir = "/usr/local/lib/sandboxd/installers"

// installMaxOutputBytes caps the installer output tail returned to the
// caller; the full log stays in the job log file.
const installMaxOutputBytes = 51200

// toolchainSpec describes one on-demand toolchain: the installer
// script in ScriptsDir, the binary code_run/spawned shells will look
// up afterwards, and how long an install may run before it is killed.
type toolchainSpec struct {
	script  string
	binary  string
	timeout time.Duration
}

var toolchainInstallers = map[string]toolchainSpec{
	"go":   {script: "install-go.sh", binary: "go", timeout: 10 * time.Minute},
	"node": {script: "install-node.sh", binary: "node", timeout: 10 * time.Minute},
	"rust": {script: "install-rust.sh", binary: "rustc", timeout: 15 * time.Minute},
}

type installToolchainArgs struct {
	Name string `json:"name"`
}

type installResult struct {
	Name       string `json:"name"`
	Status     string `json:"status"` // already_installed | installed
	BinaryPath string `json:"binary_path"`
	JobID      string `json:"job_id,omitempty"`
	LogPath    string `json:"log_path,omitempty"`
	Output     string `json:"output,omitempty"`
}

// installToolchain installs an on-demand language toolchain (go, node,
// rust) by running its installer script from ScriptsDir as a
// background shell job and waiting for it to finish. The scripts
// install under the agent's home directory in directories already on
// PATH, so the toolchain is usable by code_run and new shells as soon
// as this returns, and survives container recreations via the home
// volume. Installs are idempotent (an already-present binary is
// reported, not reinstalled) and serialized: only one install runs at
// a time. It is part of the shell group because an install is
// arbitrary code execution by another name — deployments that disable
// the shell group get no installer either, but the scripts remain
// runnable by hand from a web terminal.
func (g *Group) installToolchain(ctx context.Context, args installToolchainArgs) *mcp.CallToolResult {
	name := strings.ToLower(strings.TrimSpace(args.Name))
	spec, ok := toolchainInstallers[name]
	if !ok {
		names := make([]string, 0, len(toolchainInstallers))
		for n := range toolchainInstallers {
			names = append(names, n)
		}
		sort.Strings(names) // deterministic order for the error message
		return errorResult("install_toolchain: unknown toolchain %q (valid names: %s)", args.Name, strings.Join(names, ", "))
	}

	if path, err := agentenv.Lookup(spec.binary, g.pathDirs()); err == nil {
		payload, _ := json.Marshal(installResult{Name: name, Status: "already_installed", BinaryPath: path})
		return textResult("%s", payload)
	}

	// Serialize installs: two runs of the same installer would race on
	// the install prefix.
	if !g.installMu.TryLock() {
		return errorResult("install_toolchain: another toolchain installation is already in progress")
	}
	defer g.installMu.Unlock()

	scriptPath := filepath.Join(g.scriptsDir, spec.script)
	if _, err := os.Stat(scriptPath); err != nil {
		return errorResult("install_toolchain: installer script %q: %v", scriptPath, err)
	}

	command := "exec bash -- " + shellQuote(scriptPath)
	job, err := g.jobs.Start(g.shellBin, command, g.workspaceDir, spec.timeout)
	if err != nil {
		return errorResult("install_toolchain: start installer: %v", err)
	}

	// The job's own timer kills it at spec.timeout; poll until it
	// exits or the caller's context ends. On context cancellation the
	// job keeps running in the background and job_id/log_path below
	// let the caller poll it with shell_output.
	for {
		if running, _, _ := job.Snapshot(); !running {
			break
		}
		select {
		case <-ctx.Done():
			return errorResult("install_toolchain: context cancelled while installing %q; job %s (log %s) keeps running — poll it with shell_output", name, job.ID, job.LogPath)
		case <-time.After(200 * time.Millisecond):
		}
	}
	_, exitCode, timedOut := job.Snapshot()

	if timedOut {
		return errorResult("install_toolchain: installing %q timed out after %s (see log %s)\n%s", name, spec.timeout, job.LogPath, installLogTail(job.LogPath))
	}
	if exitCode != 0 {
		return errorResult("install_toolchain: installer for %q failed with exit code %d (see log %s)\n%s", name, exitCode, job.LogPath, installLogTail(job.LogPath))
	}
	binaryPath, err := agentenv.Lookup(spec.binary, g.pathDirs())
	if err != nil {
		return errorResult("install_toolchain: installer for %q exited 0 but %q still not found on PATH (see log %s)\n%s", name, spec.binary, job.LogPath, installLogTail(job.LogPath))
	}

	payload, _ := json.Marshal(installResult{
		Name:       name,
		Status:     "installed",
		BinaryPath: binaryPath,
		JobID:      job.ID,
		LogPath:    job.LogPath,
		Output:     installLogTail(job.LogPath),
	})
	return textResult("%s", payload)
}

// pathDirs returns the extra PATH directories from the store, or nil.
func (g *Group) pathDirs() []string {
	if g.pathStore == nil {
		return nil
	}
	return g.pathStore.Dirs()
}

// installLogTail returns the last installMaxOutputBytes of a job log
// ("" when the log cannot be read; callers point at the log path).
func installLogTail(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	offset := int64(0)
	if info.Size() > installMaxOutputBytes {
		offset = info.Size() - installMaxOutputBytes
	}
	chunk, _, _, err := readLogPage(path, offset, installMaxOutputBytes)
	if err != nil {
		return ""
	}
	return chunk
}

// shellQuote single-quotes s for a POSIX shell, escaping embedded
// single quotes. Script paths come from configuration (a fixed
// in-image directory by default), never from tool arguments, so this
// is belt-and-braces against spaces/quotes in ScriptsDir. On Windows
// the path is slash-normalised first: the shell tool runs Git Bash
// there, which does not accept backslash paths inside quotes.
func shellQuote(s string) string {
	if runtime.GOOS == "windows" {
		s = filepath.ToSlash(s)
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
