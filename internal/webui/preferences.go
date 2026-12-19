package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	// MarkdownOpenEdit opens Markdown files in the editor by default.
	MarkdownOpenEdit = "edit"
	// MarkdownOpenPreview opens Markdown files in the rendered preview by default.
	MarkdownOpenPreview = "preview"

	maxPreferencesBody = 64 << 10 // 64 KiB
)

// Preferences holds web UI preferences persisted on the agent home volume.
type Preferences struct {
	WordWrap         bool   `json:"word_wrap"`
	MarkdownOpenMode string `json:"markdown_open_mode"`
}

func defaultPreferences() Preferences {
	return Preferences{MarkdownOpenMode: MarkdownOpenEdit}
}

func normalizePreferences(p Preferences) (Preferences, error) {
	mode := strings.ToLower(strings.TrimSpace(p.MarkdownOpenMode))
	switch mode {
	case "", MarkdownOpenEdit:
		p.MarkdownOpenMode = MarkdownOpenEdit
	case MarkdownOpenPreview:
		p.MarkdownOpenMode = MarkdownOpenPreview
	default:
		return Preferences{}, fmt.Errorf("markdown_open_mode must be %q or %q", MarkdownOpenEdit, MarkdownOpenPreview)
	}
	return p, nil
}

// PreferencesStore is a concurrency-safe holder for web UI preferences. A nil
// *PreferencesStore is valid and behaves like the defaults.
type PreferencesStore struct {
	mu          sync.RWMutex
	setMu       sync.Mutex
	prefs       Preferences
	persistPath string
}

// NewPreferencesStore builds a store from an optional JSON state file. A
// missing, unreadable, or corrupt file falls back to defaults. An empty
// persistPath disables persistence.
func NewPreferencesStore(persistPath string) *PreferencesStore {
	store := &PreferencesStore{prefs: defaultPreferences(), persistPath: persistPath}
	if persistPath == "" {
		return store
	}
	data, err := os.ReadFile(persistPath)
	if err != nil {
		return store
	}
	var saved Preferences
	if err := json.Unmarshal(data, &saved); err != nil {
		return store
	}
	if normalized, err := normalizePreferences(saved); err == nil {
		store.prefs = normalized
	}
	return store
}

// Get returns a copy of the current preferences.
func (s *PreferencesStore) Get() Preferences {
	if s == nil {
		return defaultPreferences()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.prefs
}

// Set validates, persists, and stores preferences. On a persistence error the
// in-memory value is left unchanged.
func (s *PreferencesStore) Set(prefs Preferences) (Preferences, error) {
	if s == nil {
		return Preferences{}, errors.New("preferences store is nil")
	}
	normalized, err := normalizePreferences(prefs)
	if err != nil {
		return Preferences{}, err
	}
	s.setMu.Lock()
	defer s.setMu.Unlock()
	if s.persistPath != "" {
		if err := savePreferences(s.persistPath, normalized); err != nil {
			return Preferences{}, err
		}
	}
	s.mu.Lock()
	s.prefs = normalized
	s.mu.Unlock()
	return normalized, nil
}

// PersistPath returns the file preferences are written to ("" when in-memory
// only). Nil-safe.
func (s *PreferencesStore) PersistPath() string {
	if s == nil {
		return ""
	}
	return s.persistPath
}

func savePreferences(path string, prefs Preferences) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create preferences directory: %w", err)
	}
	data, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return fmt.Errorf("encode preferences: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".preferences-*.tmp")
	if err != nil {
		return fmt.Errorf("create preferences file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write preferences file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod preferences file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close preferences file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace preferences file: %w", err)
	}
	return nil
}

type preferencesResponse struct {
	WordWrap         bool   `json:"word_wrap"`
	MarkdownOpenMode string `json:"markdown_open_mode"`
	Persistent       bool   `json:"persistent"`
}

func (a *API) preferencesResponse() preferencesResponse {
	prefs := a.preferences.Get()
	return preferencesResponse{
		WordWrap:         prefs.WordWrap,
		MarkdownOpenMode: prefs.MarkdownOpenMode,
		Persistent:       a.preferences.PersistPath() != "",
	}
}

func (a *API) handlePreferencesGet(w http.ResponseWriter, _ *http.Request) {
	if a.preferences == nil {
		writeError(w, http.StatusServiceUnavailable, "web UI preferences are unavailable")
		return
	}
	writeJSON(w, http.StatusOK, a.preferencesResponse())
}

func (a *API) handlePreferencesPut(w http.ResponseWriter, r *http.Request) {
	if a.preferences == nil {
		writeError(w, http.StatusServiceUnavailable, "web UI preferences are unavailable")
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxPreferencesBody+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read request body: "+err.Error())
		return
	}
	if len(body) > maxPreferencesBody {
		writeError(w, http.StatusBadRequest, "request body too large")
		return
	}
	var req Preferences
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if _, err := a.preferences.Set(req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a.preferencesResponse())
}
