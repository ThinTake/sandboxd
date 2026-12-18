package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ThinTake/sandboxd/internal/agentenv"
	"github.com/modelcontextprotocol/go-sdk/mcp"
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
	script         string
	binary         string
	versionArgs    []string
	timeout        time.Duration
	envVar         string // installer-script env var that pins the version
	defaultVersion string
	versionPattern *regexp.Regexp
}

var toolchainInstallers = map[string]toolchainSpec{
	"go": {
		script: "install-go.sh", binary: "go", versionArgs: []string{"version"},
		timeout: 10 * time.Minute, envVar: "GO_VERSION", defaultVersion: "1.25.0",
		versionPattern: regexp.MustCompile(`^\d+\.\d+(\.\d+)?$`),
	},
	"node": {
		script: "install-node.sh", binary: "node", versionArgs: []string{"--version"},
		timeout: 10 * time.Minute, envVar: "NODE_VERSION", defaultVersion: "22.14.0",
		versionPattern: regexp.MustCompile(`^\d+\.\d+\.\d+$`),
	},
	"rust": {
		script: "install-rust.sh", binary: "rustc", versionArgs: []string{"--version"},
		timeout: 15 * time.Minute, envVar: "RUST_TOOLCHAIN", defaultVersion: "stable",
		versionPattern: regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`),
	},
	"bun": {
		script: "install-bun.sh", binary: "bun", versionArgs: []string{"--version"},
		timeout: 10 * time.Minute, envVar: "BUN_VERSION", defaultVersion: "latest",
		versionPattern: regexp.MustCompile(`^(latest|v?\d+\.\d+\.\d+)$`),
	},
}

// ToolchainStatus is one toolchain's installed state for the web UI.
type ToolchainStatus struct {
	Name           string `json:"name"`
	Binary         string `json:"binary"`
	Installed      bool   `json:"installed"`
	Managed        bool   `json:"managed"`
	Path           string `json:"path,omitempty"`
	Version        string `json:"version,omitempty"`
	DefaultVersion string `json:"default_version"`
}

// ToolchainUninstall describes a completed managed uninstall.
type ToolchainUninstall struct {
	Name    string   `json:"name"`
	Status  string   `json:"status"` // uninstalled
	Removed []string `json:"removed"`
}

// ToolchainInstall describes a started (or already-present) install.
type ToolchainInstall struct {
	Name       string `json:"name"`
	Status     string `json:"status"` // running | already_installed
	JobID      string `json:"job_id,omitempty"`
	LogPath    string `json:"log_path,omitempty"`
	BinaryPath string `json:"binary_path,omitempty"`
}

// InstallJobStatus is a point-in-time view of an install job's log tail.
type InstallJobStatus struct {
	Running  bool   `json:"running"`
	ExitCode int    `json:"exit_code"`
	TimedOut bool   `json:"timed_out"`
	Tail     string `json:"tail"`
}

// ErrToolchainUnknown, ErrInstallInProgress, and
// ErrToolchainVersionInvalid let HTTP layers map async install failures to
// 404/409/400 instead of parsing strings.
var (
	ErrToolchainUnknown        = errors.New("unknown toolchain")
	ErrInstallInProgress       = errors.New("another toolchain installation is already in progress")
	ErrToolchainVersionInvalid = errors.New("invalid toolchain version")
	ErrToolchainNotManaged     = errors.New("toolchain is not managed by sandboxd in the agent home")
)

// ToolchainNames returns the installable toolchain names, sorted.
func (g *Group) ToolchainNames() []string {
	names := make([]string, 0, len(toolchainInstallers))
	for name := range toolchainInstallers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ToolchainStatuses reports each toolchain's installed state, probing the
// binary's version when present. Cheap enough to poll from the web UI.
func (g *Group) ToolchainStatuses() []ToolchainStatus {
	statuses := make([]ToolchainStatus, 0, len(toolchainInstallers))
	for _, name := range g.ToolchainNames() {
		spec := toolchainInstallers[name]
		st := ToolchainStatus{Name: name, Binary: spec.binary, DefaultVersion: spec.defaultVersion}
		if path, err := agentenv.Lookup(spec.binary, g.pathDirs()); err == nil {
			st.Installed = true
			st.Path = path
			st.Version = toolchainVersion(path, spec.versionArgs)
			st.Managed = isManagedToolchainPath(name, path)
		}
		statuses = append(statuses, st)
	}
	return statuses
}

// managedRootsFor returns the home-relative directories an installer owns
// for a toolchain; a resolved binary under any of them was installed by
// sandboxd's scripts (as opposed to a system-wide/manual install).
func managedRootsFor(name, home string) []string {
	gopathBin := filepath.Join(envOr("GOPATH", filepath.Join(home, "go")), "bin")
	prefixBin := filepath.Join(envOr("NPM_CONFIG_PREFIX", filepath.Join(home, ".npm-global")), "bin")
	switch name {
	case "go":
		return []string{filepath.Join(home, ".local", "go"), gopathBin}
	case "node":
		return []string{filepath.Join(home, ".local", "node"), prefixBin}
	case "rust":
		return []string{
			envOr("CARGO_HOME", filepath.Join(home, ".cargo")),
			envOr("RUSTUP_HOME", filepath.Join(home, ".rustup")),
		}
	case "bun":
		return []string{filepath.Join(home, ".bun"), prefixBin}
	}
	return nil
}

// uninstallPathsFor lists exactly what an uninstall removes: the managed
// install trees plus the PATH links/wrappers the scripts created.
func uninstallPathsFor(name, home string) []string {
	gopathBin := filepath.Join(envOr("GOPATH", filepath.Join(home, "go")), "bin")
	prefixBin := filepath.Join(envOr("NPM_CONFIG_PREFIX", filepath.Join(home, ".npm-global")), "bin")
	switch name {
	case "go":
		return []string{
			filepath.Join(home, ".local", "go"),
			filepath.Join(gopathBin, "go"),
			filepath.Join(gopathBin, "gofmt"),
		}
	case "node":
		return []string{
			filepath.Join(home, ".local", "node"),
			filepath.Join(prefixBin, "node"),
			filepath.Join(prefixBin, "npm"),
			filepath.Join(prefixBin, "npx"),
			filepath.Join(prefixBin, "corepack"),
		}
	case "rust":
		return []string{
			envOr("CARGO_HOME", filepath.Join(home, ".cargo")),
			envOr("RUSTUP_HOME", filepath.Join(home, ".rustup")),
		}
	case "bun":
		return []string{
			filepath.Join(home, ".bun"),
			filepath.Join(prefixBin, "bun"),
		}
	}
	return nil
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func isManagedToolchainPath(name, path string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	for _, root := range managedRootsFor(name, home) {
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		if abs == rootAbs || strings.HasPrefix(abs, rootAbs+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// UninstallToolchain removes a sandboxd-managed toolchain install (its home
// install tree and PATH links) under the same install lock installs use, so
// an install/uninstall pair cannot race. Binaries resolved outside the
// managed roots (e.g. system-wide installs) are refused with
// ErrToolchainNotManaged — nothing outside the agent home is ever deleted.
func (g *Group) UninstallToolchain(name string) (ToolchainUninstall, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	spec, ok := toolchainInstallers[name]
	if !ok {
		return ToolchainUninstall{}, fmt.Errorf("%w %q (valid names: %s)", ErrToolchainUnknown, name, strings.Join(g.ToolchainNames(), ", "))
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ToolchainUninstall{}, fmt.Errorf("locate agent home: %w", err)
	}
	path, lookupErr := agentenv.Lookup(spec.binary, g.pathDirs())
	if lookupErr != nil || !isManagedToolchainPath(name, path) {
		return ToolchainUninstall{}, fmt.Errorf("%w: %s", ErrToolchainNotManaged, name)
	}
	if !g.installMu.TryLock() {
		return ToolchainUninstall{}, ErrInstallInProgress
	}
	defer g.installMu.Unlock()

	removed := []string{}
	for _, target := range uninstallPathsFor(name, home) {
		abs, err := filepath.Abs(target)
		if err != nil || (abs != home && !strings.HasPrefix(abs, home+string(filepath.Separator))) {
			continue // never delete outside the agent home
		}
		if _, err := os.Lstat(abs); err != nil {
			continue
		}
		if err := os.RemoveAll(abs); err != nil {
			return ToolchainUninstall{}, fmt.Errorf("remove %s: %w", abs, err)
		}
		removed = append(removed, abs)
	}
	if len(removed) == 0 {
		return ToolchainUninstall{}, fmt.Errorf("%w: %s (no managed files found)", ErrToolchainNotManaged, name)
	}
	return ToolchainUninstall{Name: name, Status: "uninstalled", Removed: removed}, nil
}

func toolchainVersion(path string, args []string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = agentenv.SanitizeEnviron(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	return line
}

// IsInstallingToolchain reports whether an install (sync MCP or async web
// UI) currently holds the install lock.
func (g *Group) IsInstallingToolchain() bool {
	if g == nil {
		return false
	}
	if g.installMu.TryLock() {
		g.installMu.Unlock()
		return false
	}
	return true
}

// validateToolchainVersion checks a caller-supplied version against the
// toolchain's pattern. Empty means "use the script default" and is valid.
// The version reaches the installer only as an env var, never in a shell
// string, but strict shape checks keep odd values from becoming surprises
// in download URLs or rustup toolchain specs.
func validateToolchainVersion(spec toolchainSpec, version string) error {
	if version == "" || spec.versionPattern.MatchString(version) {
		return nil
	}
	return fmt.Errorf("%w %q for %s (expected e.g. %s)", ErrToolchainVersionInvalid, version, spec.binary, spec.defaultVersion)
}

// installEnv builds the env overrides for a pinned-version install. A
// non-empty version also forces reinstall, so an explicit version can
// upgrade/downgrade an already-installed toolchain.
func installEnv(spec toolchainSpec, version string) []string {
	if version == "" {
		return nil
	}
	return []string{spec.envVar + "=" + version, "FORCE=1"}
}

// StartToolchainInstall starts an installer as a background job without
// waiting for it (the web UI polls InstallJobStatus for progress). The
// install lock is held until the job exits, so concurrent starts — from
// the UI or the synchronous MCP tool — get ErrInstallInProgress. A
// non-empty version pins the install (FORCE=1 even when already present);
// empty uses the script default and reports already_installed when present.
func (g *Group) StartToolchainInstall(name, version string) (ToolchainInstall, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	version = strings.TrimSpace(version)
	spec, ok := toolchainInstallers[name]
	if !ok {
		return ToolchainInstall{}, fmt.Errorf("%w %q (valid names: %s)", ErrToolchainUnknown, name, strings.Join(g.ToolchainNames(), ", "))
	}
	if err := validateToolchainVersion(spec, version); err != nil {
		return ToolchainInstall{}, err
	}
	if path, err := agentenv.Lookup(spec.binary, g.pathDirs()); err == nil && version == "" {
		return ToolchainInstall{Name: name, Status: "already_installed", BinaryPath: path}, nil
	}
	if !g.installMu.TryLock() {
		return ToolchainInstall{}, ErrInstallInProgress
	}
	scriptPath := filepath.Join(g.scriptsDir, spec.script)
	if _, err := os.Stat(scriptPath); err != nil {
		g.installMu.Unlock()
		return ToolchainInstall{}, fmt.Errorf("installer script %q: %w", scriptPath, err)
	}
	job, err := g.jobs.StartWithEnv(g.shellBin, "exec bash -- "+shellQuote(scriptPath), g.workspaceDir, spec.timeout, installEnv(spec, version))
	if err != nil {
		g.installMu.Unlock()
		return ToolchainInstall{}, fmt.Errorf("start installer: %w", err)
	}
	go func() {
		<-job.done
		g.installMu.Unlock()
	}()
	return ToolchainInstall{Name: name, Status: "running", JobID: job.ID, LogPath: job.LogPath}, nil
}

// InstallJobStatus returns the current state and log tail of an install job.
func (g *Group) InstallJobStatus(jobID string) (InstallJobStatus, bool) {
	job, ok := g.jobs.Get(jobID)
	if !ok {
		return InstallJobStatus{}, false
	}
	running, exitCode, timedOut := job.Snapshot()
	return InstallJobStatus{
		Running:  running,
		ExitCode: exitCode,
		TimedOut: timedOut,
		Tail:     installLogTail(job.LogPath),
	}, true
}

type installToolchainArgs struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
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

	version := strings.TrimSpace(args.Version)
	if err := validateToolchainVersion(spec, version); err != nil {
		return errorResult("install_toolchain: %v", err)
	}
	if path, err := agentenv.Lookup(spec.binary, g.pathDirs()); err == nil && version == "" {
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
	job, err := g.jobs.StartWithEnv(g.shellBin, command, g.workspaceDir, spec.timeout, installEnv(spec, version))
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
