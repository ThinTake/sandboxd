package webui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ThinTake/sandboxd/internal/tools/files"
)

const maxWorkspaceStateBytes = 2 << 20 // 2 MiB per workspace snapshot

// WorkspaceInfo describes the active web UI workspace directory.
type WorkspaceInfo struct {
	WorkspaceDir string `json:"workspace_dir"`
	DefaultDir   string `json:"default_dir"`
	Persistent   bool   `json:"persistent"`
}

// workspaceFile is the on-disk shape of workspace.json. Editor state is kept
// per workspace directory so switching folders preserves each folder's tabs.
type workspaceFile struct {
	WorkspaceDir string                     `json:"workspace_dir"`
	States       map[string]json.RawMessage `json:"states,omitempty"`
}

// WorkspaceStore holds the active web UI workspace directory and per-workspace
// editor snapshots. It is persisted on the agent home volume.
type WorkspaceStore struct {
	mu            sync.Mutex
	workspaceDir  string
	defaultDir    string
	initialGuard  *files.PathGuard
	allowExternal bool
	persistPath   string
	states        map[string]json.RawMessage
}

// NewWorkspaceStore builds a workspace store seeded with defaultDir. A
// persisted directory is used only when it still exists and passes the same
// path restrictions as the initial workspace. Invalid or corrupt files fall
// back to defaults.
func NewWorkspaceStore(defaultDir, persistPath string, allowExternal bool) *WorkspaceStore {
	guard := files.NewPathGuard(defaultDir, allowExternal)
	def := guard.Workspace()
	store := &WorkspaceStore{
		workspaceDir:  def,
		defaultDir:    def,
		initialGuard:  guard,
		allowExternal: allowExternal,
		persistPath:   persistPath,
		states:        make(map[string]json.RawMessage),
	}
	if persistPath == "" {
		return store
	}
	data, err := os.ReadFile(persistPath)
	if err != nil {
		return store
	}
	var saved workspaceFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return store
	}
	for dir, raw := range saved.States {
		if len(raw) == 0 || len(raw) > maxWorkspaceStateBytes || !json.Valid(raw) {
			continue
		}
		store.states[dir] = append(json.RawMessage(nil), raw...)
	}
	if strings.TrimSpace(saved.WorkspaceDir) != "" {
		if dir, err := store.resolveDir(saved.WorkspaceDir); err == nil {
			if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
				store.workspaceDir = dir
			}
		}
	}
	return store
}

func expandWorkspaceHome(input string) (string, error) {
	if input != "~" && !strings.HasPrefix(input, "~/") && !strings.HasPrefix(input, `~\`) {
		return input, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("home directory is unavailable")
	}
	if input == "~" {
		return home, nil
	}
	return filepath.Join(home, input[2:]), nil
}

func (s *WorkspaceStore) resolveDir(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", errors.New("directory path is required")
	}
	expanded, err := expandWorkspaceHome(trimmed)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		return "", fmt.Errorf("directory path must be absolute: %q", trimmed)
	}
	resolved, err := s.initialGuard.Resolve(expanded)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is not a directory", resolved)
	}
	return filepath.Clean(resolved), nil
}

// Dir returns the active workspace directory.
func (s *WorkspaceStore) Dir() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workspaceDir
}

// Info returns the active and default workspace directories.
func (s *WorkspaceStore) Info() WorkspaceInfo {
	if s == nil {
		return WorkspaceInfo{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return WorkspaceInfo{
		WorkspaceDir: s.workspaceDir,
		DefaultDir:   s.defaultDir,
		Persistent:   s.persistPath != "",
	}
}

// PersistPath returns the state file path ("" when in-memory only). Nil-safe.
func (s *WorkspaceStore) PersistPath() string {
	if s == nil {
		return ""
	}
	return s.persistPath
}

// Switch validates and persists a new active workspace directory.
func (s *WorkspaceStore) Switch(input string) (WorkspaceInfo, error) {
	if s == nil {
		return WorkspaceInfo{}, errors.New("workspace store is nil")
	}
	dir, err := s.resolveDir(input)
	if err != nil {
		return WorkspaceInfo{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.workspaceDir
	s.workspaceDir = dir
	if err := s.saveLocked(); err != nil {
		s.workspaceDir = prev
		return WorkspaceInfo{}, err
	}
	return WorkspaceInfo{
		WorkspaceDir: s.workspaceDir,
		DefaultDir:   s.defaultDir,
		Persistent:   s.persistPath != "",
	}, nil
}

// State returns the saved editor snapshot for the active workspace (nil when
// none exists).
func (s *WorkspaceStore) State() json.RawMessage {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw := s.states[s.workspaceDir]
	if len(raw) == 0 {
		return nil
	}
	return append(json.RawMessage(nil), raw...)
}

// SetState validates and persists the editor snapshot for the active
// workspace. On a persistence error the previous state is kept.
func (s *WorkspaceStore) SetState(raw json.RawMessage) error {
	if s == nil {
		return errors.New("workspace store is nil")
	}
	if len(raw) == 0 || len(raw) > maxWorkspaceStateBytes {
		return fmt.Errorf("workspace state must be at most %d bytes", maxWorkspaceStateBytes)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return errors.New("workspace state must be a JSON object")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, hadPrev := s.states[s.workspaceDir]
	s.states[s.workspaceDir] = append(json.RawMessage(nil), trimmed...)
	if err := s.saveLocked(); err != nil {
		if hadPrev {
			s.states[s.workspaceDir] = prev
		} else {
			delete(s.states, s.workspaceDir)
		}
		return err
	}
	return nil
}

func (s *WorkspaceStore) saveLocked() error {
	if s.persistPath == "" {
		return nil
	}
	dir := filepath.Dir(s.persistPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create workspace state directory: %w", err)
	}
	data, err := json.MarshalIndent(workspaceFile{
		WorkspaceDir: s.workspaceDir,
		States:       s.states,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode workspace state: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".workspace-*.tmp")
	if err != nil {
		return fmt.Errorf("create workspace state file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write workspace state file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod workspace state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close workspace state file: %w", err)
	}
	if err := os.Rename(tmpName, s.persistPath); err != nil {
		return fmt.Errorf("replace workspace state file: %w", err)
	}
	return nil
}

type workspaceStateResponse struct {
	WorkspaceDir string          `json:"workspace_dir"`
	State        json.RawMessage `json:"state"`
	Persistent   bool            `json:"persistent"`
}

// DirectoryItem is one folder in the workspace directory picker.
type DirectoryItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// DirectoryShortcut is a quick location in the workspace directory picker.
type DirectoryShortcut struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

// DirectoryListing is the response for browsing folders in the workspace picker.
type DirectoryListing struct {
	Path        string              `json:"path"`
	Parent      string              `json:"parent,omitempty"`
	Directories []DirectoryItem     `json:"directories"`
	Shortcuts   []DirectoryShortcut `json:"shortcuts"`
}

// BrowseDirs lists the subdirectories of a directory allowed for workspace
// switching. Empty input starts at the active workspace directory.
func (s *WorkspaceStore) BrowseDirs(input string) (DirectoryListing, error) {
	if s == nil {
		return DirectoryListing{}, errors.New("workspace store is nil")
	}
	if strings.TrimSpace(input) == "" {
		input = s.Dir()
	}
	dir, err := s.resolveDir(input)
	if err != nil {
		return DirectoryListing{}, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return DirectoryListing{}, err
	}
	listing := DirectoryListing{
		Path:        dir,
		Directories: make([]DirectoryItem, 0),
		Shortcuts:   make([]DirectoryShortcut, 0),
	}
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 {
			target, statErr := os.Stat(child)
			if statErr != nil || !target.IsDir() {
				continue
			}
		} else if !entry.IsDir() {
			continue
		}
		resolved, resolveErr := s.resolveDir(child)
		if resolveErr != nil {
			continue
		}
		listing.Directories = append(listing.Directories, DirectoryItem{Name: entry.Name(), Path: resolved})
	}
	if parent := filepath.Dir(dir); parent != dir {
		if resolved, resolveErr := s.resolveDir(parent); resolveErr == nil {
			listing.Parent = resolved
		}
	}
	seen := make(map[string]bool)
	addShortcut := func(label, candidate string) {
		if candidate == "" {
			return
		}
		resolved, resolveErr := s.resolveDir(candidate)
		if resolveErr != nil || seen[resolved] {
			return
		}
		seen[resolved] = true
		listing.Shortcuts = append(listing.Shortcuts, DirectoryShortcut{Label: label, Path: resolved})
	}
	addShortcut("Workspace", s.defaultDir)
	if home, homeErr := os.UserHomeDir(); homeErr == nil {
		addShortcut("Home", home)
	}
	root := string(os.PathSeparator)
	if volume := filepath.VolumeName(dir); volume != "" {
		root = volume + string(os.PathSeparator)
	}
	addShortcut("Root", root)
	return listing, nil
}

func (a *API) handleWorkspaceBrowse(w http.ResponseWriter, r *http.Request) {
	if a.workspace == nil {
		writeError(w, http.StatusServiceUnavailable, "workspace switching is unavailable")
		return
	}
	listing, err := a.workspace.BrowseDirs(r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, listing)
}

func (a *API) handleWorkspaceGet(w http.ResponseWriter, _ *http.Request) {
	if a.workspace == nil {
		writeError(w, http.StatusServiceUnavailable, "workspace switching is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, a.workspace.Info())
}

func (a *API) handleWorkspacePut(w http.ResponseWriter, r *http.Request) {
	if a.workspace == nil {
		writeError(w, http.StatusServiceUnavailable, "workspace switching is unavailable")
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read request body: "+err.Error())
		return
	}
	var req struct {
		WorkspaceDir string `json:"workspace_dir"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	info, err := a.workspace.Switch(req.WorkspaceDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	a.setGuard(files.NewPathGuard(info.WorkspaceDir, a.initialGuard.AllowExternal()))
	writeJSON(w, http.StatusOK, info)
}

func (a *API) handleWorkspaceStateGet(w http.ResponseWriter, _ *http.Request) {
	if a.workspace == nil {
		writeError(w, http.StatusServiceUnavailable, "workspace state is unavailable")
		return
	}
	info := a.workspace.Info()
	writeJSON(w, http.StatusOK, workspaceStateResponse{
		WorkspaceDir: info.WorkspaceDir,
		State:        a.workspace.State(),
		Persistent:   info.Persistent,
	})
}

func (a *API) handleWorkspaceStatePut(w http.ResponseWriter, r *http.Request) {
	if a.workspace == nil {
		writeError(w, http.StatusServiceUnavailable, "workspace state is unavailable")
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWorkspaceStateBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read request body: "+err.Error())
		return
	}
	if len(body) > maxWorkspaceStateBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "workspace state too large")
		return
	}
	if err := a.workspace.SetState(json.RawMessage(body)); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"saved": true})
}
