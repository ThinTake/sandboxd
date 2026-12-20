// Package agentenv holds the extra directories prepended to PATH for
// processes sandboxd spawns on behalf of the agent (the shell tool,
// code_run, and web UI terminals).
//
// A daemon-wide environment cannot be changed in .bashrc: the agent shell
// runs as `bash -c`, a non-interactive shell that never reads .bashrc.
// Instead the extra directories live in a small mutex-guarded store seeded
// from configuration (tools.shell.extra_path_dirs /
// SANDBOX_TOOLS_SHELL_EXTRA_PATH_DIRS) and editable at runtime through the
// web UI (PUT /api/v1/settings/shell-path). UI saves are persisted to a JSON
// file (by default ~/.sandboxd/agent-path.json, which in Docker sits on the
// persistent /home/agent volume) so they survive restarts; when the file
// exists it wins over the configured initial value.
package agentenv

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// Limits guarding against accidental unbounded PATH growth via the API.
const (
	MaxDirs      = 128
	MaxDirLength = 4096
)

// Store is a concurrency-safe holder for the extra PATH directories. A nil
// *Store is valid everywhere it is consumed and behaves like an empty store.
type Store struct {
	mu          sync.RWMutex
	setMu       sync.Mutex // serialises Set so file + memory stay in step
	dirs        []string
	persistPath string
}

type persistedFile struct {
	ExtraPathDirs []string `json:"extra_path_dirs"`
}

// NewStore builds a Store from initial directories (from configuration).
// When persistPath names an existing file written by a previous UI save,
// its directories replace initial; a missing or unreadable/corrupt file
// falls back to initial so a hand-edited file can never brick startup.
// An empty persistPath disables persistence (in-memory only).
func NewStore(initial []string, persistPath string) (*Store, error) {
	dirs, err := Normalize(initial)
	if err != nil {
		return nil, fmt.Errorf("agentenv: %w", err)
	}
	store := &Store{dirs: dirs, persistPath: persistPath}
	if persistPath == "" {
		return store, nil
	}
	data, err := os.ReadFile(persistPath)
	if err != nil {
		return store, nil // missing file is the normal first-run case
	}
	var saved persistedFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return store, nil
	}
	if savedDirs, err := Normalize(saved.ExtraPathDirs); err == nil {
		store.dirs = savedDirs
	}
	return store, nil
}

// Dirs returns a copy of the current extra directories, in priority order.
func (s *Store) Dirs() []string {
	if s == nil {
		return []string{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.dirs))
	copy(out, s.dirs)
	return out
}

// Set replaces the extra directories (after normalization) and persists
// them when a persist path is configured. On a persistence error the
// in-memory value is left unchanged.
func (s *Store) Set(dirs []string) ([]string, error) {
	if s == nil {
		return nil, errors.New("agentenv: store is nil")
	}
	normalized, err := Normalize(dirs)
	if err != nil {
		return nil, fmt.Errorf("agentenv: %w", err)
	}
	s.setMu.Lock()
	defer s.setMu.Unlock()
	if s.persistPath != "" {
		if err := savePersisted(s.persistPath, normalized); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	s.dirs = normalized
	s.mu.Unlock()
	return s.Dirs(), nil
}

// PersistPath returns the file UI saves are written to ("" when in-memory
// only). Nil-safe.
func (s *Store) PersistPath() string {
	if s == nil {
		return ""
	}
	return s.persistPath
}

// Environ returns base with daemon authentication secrets stripped and its
// PATH entry replaced by EffectivePath over the store's directories. With no
// extra directories and no secrets in base, base is returned unchanged. Nil-safe.
func (s *Store) Environ(base []string) []string {
	clean := SanitizeEnviron(base)
	if s == nil {
		return clean
	}
	dirs := s.Dirs()
	if len(dirs) == 0 {
		return clean
	}
	out := make([]string, 0, len(clean)+1)
	replaced := false
	for _, entry := range clean {
		key, value, hasEq := strings.Cut(entry, "=")
		if hasEq && strings.EqualFold(key, "PATH") {
			if !replaced {
				out = append(out, "PATH="+EffectivePath(dirs, value))
				replaced = true
			}
			continue // drop any duplicate PATH entries
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, "PATH="+EffectivePath(dirs, ""))
	}
	return out
}

// SanitizeEnviron removes daemon authentication secrets (such as API keys)
// from base so spawned agent processes (shell, code_run, terminals) do not
// inherit them in their environment.
func SanitizeEnviron(base []string) []string {
	hasSecret := false
	for _, entry := range base {
		if isSecretEnvEntry(entry) {
			hasSecret = true
			break
		}
	}
	if !hasSecret {
		return base
	}
	out := make([]string, 0, len(base))
	for _, entry := range base {
		if isSecretEnvEntry(entry) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func isSecretEnvEntry(entry string) bool {
	key, _, hasEq := strings.Cut(entry, "=")
	if !hasEq {
		return false
	}
	return strings.EqualFold(key, "SANDBOX_API_KEY") ||
		strings.EqualFold(key, "SANDBOX_AUTH_API_KEYS") ||
		strings.EqualFold(key, "SANDBOX_AUTH_OIDC_CLIENT_SECRET")
}

// EffectivePath joins dirs ahead of base (a PATH string), dropping empty
// and duplicate entries while preserving order.
func EffectivePath(dirs []string, base string) string {
	seen := make(map[string]bool)
	parts := make([]string, 0, len(dirs))
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || seen[dir] {
			return
		}
		seen[dir] = true
		parts = append(parts, dir)
	}
	for _, dir := range dirs {
		add(dir)
	}
	for _, dir := range filepath.SplitList(base) {
		add(dir)
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

// Lookup resolves name to an executable, searching dirs first and then the
// process PATH — the same precedence the spawned child's PATH will have.
func Lookup(name string, dirs []string) (string, error) {
	if name == "" {
		return "", errors.New("agentenv: empty executable name")
	}
	if strings.ContainsRune(name, os.PathSeparator) {
		return exec.LookPath(name)
	}
	search := append([]string{}, dirs...)
	search = append(search, filepath.SplitList(os.Getenv("PATH"))...)
	for _, dir := range search {
		if dir == "" {
			continue
		}
		for _, candidate := range candidateNames(name) {
			path := filepath.Join(dir, candidate)
			info, err := os.Stat(path)
			if err != nil || info.IsDir() || !isExecutable(info) {
				continue
			}
			return path, nil
		}
	}
	return "", fmt.Errorf("exec: %q: executable file not found in $PATH", name)
}

func candidateNames(name string) []string {
	if runtime.GOOS != "windows" || filepath.Ext(name) != "" {
		return []string{name}
	}
	exts := filepath.SplitList(os.Getenv("PATHEXT"))
	if len(exts) == 0 {
		exts = []string{".COM", ".EXE", ".BAT", ".CMD"}
	}
	names := make([]string, 0, len(exts)+1)
	names = append(names, name)
	for _, ext := range exts {
		if ext != "" {
			names = append(names, name+ext)
		}
	}
	return names
}

func isExecutable(info os.FileInfo) bool {
	if runtime.GOOS == "windows" {
		return true // extension (PATHEXT) already filtered candidates
	}
	return info.Mode()&0o111 != 0
}

// Normalize flattens entries (splitting newlines, commas, and PATH-style
// list separators, so a pasted PATH string or a comma-separated list both
// work), trims whitespace and matching surrounding quotes, expands ~ and
// $HOME, cleans each directory, and requires an absolute result.
// Duplicates are dropped, order preserved.
func Normalize(dirs []string) ([]string, error) {
	out := []string{}
	seen := make(map[string]bool)
	for _, raw := range strings.Split(strings.Join(dirs, "\n"), "\n") {
		for _, entry := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == rune(os.PathListSeparator)
		}) {
			entry = strings.TrimSpace(entry)
			entry = stripMatchingQuotes(entry)
			if entry == "" {
				continue
			}
			if strings.ContainsRune(entry, '\x00') {
				return nil, fmt.Errorf("path entry %q contains a NUL byte", entry)
			}
			if len(entry) > MaxDirLength {
				return nil, fmt.Errorf("path entry exceeds %d characters", MaxDirLength)
			}
			expanded, err := expandHome(entry)
			if err != nil {
				return nil, err
			}
			cleaned := filepath.Clean(expanded)
			if !filepath.IsAbs(cleaned) {
				return nil, fmt.Errorf("path entry %q is not an absolute path (use a full path like /home/agent/bin or ~/bin)", entry)
			}
			if seen[cleaned] {
				continue
			}
			seen[cleaned] = true
			out = append(out, cleaned)
			if len(out) > MaxDirs {
				return nil, fmt.Errorf("too many path entries (max %d)", MaxDirs)
			}
		}
	}
	return out, nil
}

func stripMatchingQuotes(entry string) string {
	if len(entry) >= 2 {
		first, last := entry[0], entry[len(entry)-1]
		if first == last && (first == '"' || first == '\'') {
			return entry[1 : len(entry)-1]
		}
	}
	return entry
}

func expandHome(entry string) (string, error) {
	rest, isHome := "", false
	switch {
	case entry == "~":
		isHome = true
	case strings.HasPrefix(entry, "~/"):
		rest, isHome = entry[2:], true
	case entry == "$HOME" || entry == "${HOME}":
		isHome = true
	case strings.HasPrefix(entry, "$HOME/"):
		rest, isHome = entry[len("$HOME/"):], true
	case strings.HasPrefix(entry, "${HOME}/"):
		rest, isHome = entry[len("${HOME}/"):], true
	}
	if !isHome {
		return entry, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("path entry %q uses ~/$HOME but the home directory cannot be determined", entry)
	}
	if rest == "" {
		return home, nil
	}
	return filepath.Join(home, rest), nil
}

func savePersisted(path string, dirs []string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("agentenv: create state directory: %w", err)
	}
	data, err := json.MarshalIndent(persistedFile{ExtraPathDirs: dirs}, "", "  ")
	if err != nil {
		return fmt.Errorf("agentenv: encode state: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".agent-path-*.tmp")
	if err != nil {
		return fmt.Errorf("agentenv: create state file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("agentenv: write state file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("agentenv: chmod state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("agentenv: close state file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("agentenv: replace state file: %w", err)
	}
	return nil
}
