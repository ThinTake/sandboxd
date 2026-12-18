// Package terminal manages persistent shell sessions for the sandboxd web UI.
//
// Each Session owns a real PTY on Unix (github.com/creack/pty) and a
// pipe-backed shell process on Windows, where creack/pty cannot create a real
// pseudo-terminal. Both backends expose the same Session API: a 64 KiB
// scrollback ring buffer, a fan-out subscriber set, resize, and process-group
// kill. Disconnecting a websocket subscriber never terminates the shell.
package terminal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ThinTake/sandboxd/internal/agentenv"
	"github.com/ThinTake/sandboxd/internal/tools/files"
)

const (
	// DefaultScrollbackBytes is the size of each session's output ring buffer.
	DefaultScrollbackBytes = 64 * 1024
	// DefaultMaxTabs is used when Options.MaxTabs is not positive.
	DefaultMaxTabs = 10
	// DefaultCols and DefaultRows are the initial terminal dimensions.
	DefaultCols uint16 = 80
	DefaultRows uint16 = 24

	subscriberBuffer = 256
	deleteGrace      = 2 * time.Second
)

// Status is the lifecycle state of a terminal session.
type Status string

const (
	// StatusRunning means the shell process has not exited yet.
	StatusRunning Status = "running"
	// StatusExited means the shell process has exited (or been killed).
	StatusExited Status = "exited"
)

// Errors returned by Manager. HTTP handlers map these to status codes.
var (
	// ErrTabLimit is returned when creating a session would exceed MaxTabs.
	ErrTabLimit = errors.New("terminal tab limit reached")
	// ErrNotFound is returned for an unknown session ID.
	ErrNotFound = errors.New("terminal session not found")
	// ErrInvalidCwd is returned when the requested working directory is not a
	// usable directory inside the allowed path boundary.
	ErrInvalidCwd = errors.New("invalid working directory")
)

// Options configures a Manager.
type Options struct {
	// ShellBin is the shell executable. Empty means /bin/bash.
	ShellBin string
	// WorkspaceDir is the default working directory and the PathGuard root.
	WorkspaceDir string
	// AllowExternalPaths permits cwd values outside WorkspaceDir.
	AllowExternalPaths bool
	// MaxTabs caps the number of retained sessions (running and exited).
	MaxTabs int
	// ScrollbackBytes overrides DefaultScrollbackBytes when positive.
	ScrollbackBytes int
	// PathStore, when set, supplies extra directories prepended to PATH
	// for newly spawned terminal shells. Existing sessions keep the
	// environment they started with. Nil means inherit PATH unchanged.
	PathStore *agentenv.Store
}

// Manager owns the terminal sessions of one daemon.
type Manager struct {
	shellBin   string
	guard      *files.PathGuard
	maxTabs    int
	scrollback int
	pathStore  *agentenv.Store

	idCounter    atomic.Uint64
	titleCounter atomic.Uint64

	mu       sync.RWMutex
	sessions map[string]*Session
}

// NewManager builds a manager. It does not spawn a shell until Start is called.
func NewManager(opts Options) *Manager {
	shellBin := strings.TrimSpace(opts.ShellBin)
	if shellBin == "" {
		shellBin = "/bin/bash"
	}
	maxTabs := opts.MaxTabs
	if maxTabs <= 0 {
		maxTabs = DefaultMaxTabs
	}
	scrollback := opts.ScrollbackBytes
	if scrollback <= 0 {
		scrollback = DefaultScrollbackBytes
	}
	return &Manager{
		shellBin:   shellBin,
		guard:      files.NewPathGuard(opts.WorkspaceDir, opts.AllowExternalPaths),
		maxTabs:    maxTabs,
		scrollback: scrollback,
		pathStore:  opts.PathStore,
		sessions:   make(map[string]*Session),
	}
}

// Start spawns a new shell. Empty title gets "Terminal N"; empty cwd uses the
// workspace. Creation over the tab cap fails with ErrTabLimit (HTTP 429).
func (m *Manager) Start(title, cwd string) (*Session, error) {
	resolvedCwd, err := m.resolveCwd(cwd)
	if err != nil {
		return nil, err
	}

	title = strings.TrimSpace(title)
	if title == "" {
		title = fmt.Sprintf("Terminal %d", m.titleCounter.Add(1))
	}

	// Hold the manager lock while spawning so two concurrent creates cannot
	// both observe a free slot below the cap.
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sessions) >= m.maxTabs {
		return nil, fmt.Errorf("%w (max %d)", ErrTabLimit, m.maxTabs)
	}

	id := m.newSessionID()
	session, err := newSession(id, title, resolvedCwd, m.shellBin, m.scrollback, m.environ())
	if err != nil {
		return nil, err
	}
	m.sessions[id] = session
	session.start()
	return session, nil
}

func (m *Manager) resolveCwd(cwd string) (string, error) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return m.guard.Workspace(), nil
	}
	resolved, err := m.guard.Resolve(cwd)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidCwd, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidCwd, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: %q is not a directory", ErrInvalidCwd, cwd)
	}
	return resolved, nil
}

func (m *Manager) newSessionID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return hex.EncodeToString(raw[:])
	}
	return fmt.Sprintf("t%d", m.idCounter.Add(1))
}

// Get returns a session by ID. Exited sessions remain addressable until they
// are deleted.
func (m *Manager) Get(id string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	session, ok := m.sessions[id]
	return session, ok
}

// List returns snapshots of every retained session, running or exited, sorted
// by creation time.
func (m *Manager) List() []Info {
	m.mu.RLock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, session := range m.sessions {
		sessions = append(sessions, session)
	}
	m.mu.RUnlock()

	infos := make([]Info, 0, len(sessions))
	for _, session := range sessions {
		infos = append(infos, session.Info())
	}
	sort.Slice(infos, func(i, j int) bool {
		if infos[i].CreatedAt.Equal(infos[j].CreatedAt) {
			return infos[i].ID < infos[j].ID
		}
		return infos[i].CreatedAt.Before(infos[j].CreatedAt)
	})
	return infos
}

// RunningPIDs returns the shell PIDs of sessions that are still running,
// for process-source classification (web UI terminals and their descendants).
func (m *Manager) RunningPIDs() map[int]bool {
	m.mu.RLock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, session := range m.sessions {
		sessions = append(sessions, session)
	}
	m.mu.RUnlock()

	pids := make(map[int]bool)
	for _, session := range sessions {
		session.mu.Lock()
		running := session.status == StatusRunning
		session.mu.Unlock()
		if !running || session.proc == nil {
			continue
		}
		if pid := session.proc.PID(); pid > 0 {
			pids[pid] = true
		}
	}
	return pids
}

// Rename updates a session's display title.
func (m *Manager) Rename(id, title string) (Info, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Info{}, errors.New("title is required")
	}
	session, ok := m.Get(id)
	if !ok {
		return Info{}, ErrNotFound
	}
	session.mu.Lock()
	session.title = title
	session.mu.Unlock()
	return session.Info(), nil
}

// Delete kills the session's process group and removes it from the manager.
// It waits briefly for the shell to exit so callers observe a settled process.
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	session, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	delete(m.sessions, id)
	m.mu.Unlock()

	_ = session.Kill()
	select {
	case <-session.done:
	case <-time.After(deleteGrace):
		// Closing the PTY/pipe master releases the reader and, on Unix,
		// delivers SIGHUP to the foreground process group.
		_ = session.proc.Close()
		select {
		case <-session.done:
		case <-time.After(deleteGrace):
		}
	}
	return nil
}

// Shutdown kills every retained session and waits for their readers to settle
// or for ctx to expire.
func (m *Manager) Shutdown(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.RLock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, session := range m.sessions {
		sessions = append(sessions, session)
	}
	m.mu.RUnlock()

	for _, session := range sessions {
		_ = session.Kill()
	}
	for _, session := range sessions {
		select {
		case <-session.done:
		case <-ctx.Done():
			for _, other := range sessions {
				_ = other.proc.Close()
			}
			return ctx.Err()
		}
	}
	return nil
}

// Info is the JSON-safe snapshot of a Session.
type Info struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	Cwd       string    `json:"cwd"`
	Status    Status    `json:"status"`
	ExitCode  *int      `json:"exit_code,omitempty"`
	Cols      uint16    `json:"cols"`
	Rows      uint16    `json:"rows"`
}

// Session is one persistent shell tab.
type Session struct {
	// ID, CreatedAt and Cwd are immutable after construction.
	ID        string
	CreatedAt time.Time
	Cwd       string

	proc       process
	scrollback int
	done       chan struct{}

	mu       sync.Mutex
	title    string
	status   Status
	exitCode int
	cols     uint16
	rows     uint16
	ring     *ringBuffer
	subs     map[uint64]chan []byte
	nextSub  uint64
}

// environ returns the environment for a new terminal shell: the daemon's
// environment with any extra PATH directories prepended.
func (m *Manager) environ() []string {
	if m.pathStore == nil {
		return os.Environ()
	}
	return m.pathStore.Environ(os.Environ())
}

func newSession(id, title, cwd, shellBin string, scrollback int, env []string) (*Session, error) {
	proc, err := newProcess(shellBin, cwd, DefaultCols, DefaultRows, env)
	if err != nil {
		return nil, fmt.Errorf("start shell %q: %w", shellBin, err)
	}
	return &Session{
		ID:         id,
		CreatedAt:  time.Now().UTC(),
		Cwd:        cwd,
		proc:       proc,
		scrollback: scrollback,
		done:       make(chan struct{}),
		title:      title,
		status:     StatusRunning,
		cols:       DefaultCols,
		rows:       DefaultRows,
		ring:       newRingBuffer(scrollback),
		subs:       make(map[uint64]chan []byte),
	}, nil
}

func (s *Session) start() {
	go s.run()
}

func (s *Session) run() {
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 32*1024)
		for {
			n, err := s.proc.Read(buf)
			if n > 0 {
				s.appendOutput(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	_ = s.proc.Wait()
	exitCode := s.proc.ExitCode()
	s.proc.Finish(readDone)
	s.markExited(exitCode)
}

// Info returns a consistent snapshot of the session state.
func (s *Session) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Report the shell's live directory while it runs so relative paths
	// printed after a `cd` resolve where the user actually is; s.Cwd (the
	// start directory) is the fallback everywhere else.
	cwd := s.Cwd
	if s.status == StatusRunning && s.proc != nil {
		if live := s.proc.LiveCwd(); live != "" {
			cwd = live
		}
	}
	info := Info{
		ID:        s.ID,
		Title:     s.title,
		CreatedAt: s.CreatedAt,
		Cwd:       cwd,
		Status:    s.status,
		Cols:      s.cols,
		Rows:      s.rows,
	}
	if s.status == StatusExited {
		code := s.exitCode
		info.ExitCode = &code
	}
	return info
}

// Done is closed once the shell process has exited and its final output has
// been appended to the scrollback ring.
func (s *Session) Done() <-chan struct{} { return s.done }

// Write sends raw bytes to the shell's stdin.
func (s *Session) Write(p []byte) (int, error) {
	return s.proc.Write(p)
}

// Resize records the new dimensions and applies them to the PTY. On the
// Windows pipe fallback only the recorded state changes, because pipe-backed
// shells have no terminal to resize.
func (s *Session) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return errors.New("resize requires positive cols and rows")
	}
	if err := s.proc.Resize(cols, rows); err != nil {
		return err
	}
	s.mu.Lock()
	s.cols = cols
	s.rows = rows
	s.mu.Unlock()
	return nil
}

// Kill terminates the shell's process group.
func (s *Session) Kill() error {
	if s == nil || s.proc == nil {
		return nil
	}
	return s.proc.Signal()
}

// Subscription is one websocket client's view of a session's output stream.
type Subscription struct {
	session    *Session
	id         uint64
	ch         chan []byte
	registered bool
}

// C returns the output channel. It is closed when the session exits or the
// subscription is closed.
func (sub *Subscription) C() <-chan []byte {
	if sub == nil {
		return nil
	}
	return sub.ch
}

// Close removes the subscription. It is safe to call more than once.
func (sub *Subscription) Close() {
	if sub == nil || sub.session == nil || !sub.registered {
		return
	}
	sub.session.mu.Lock()
	defer sub.session.mu.Unlock()
	if ch, ok := sub.session.subs[sub.id]; ok {
		delete(sub.session.subs, sub.id)
		close(ch)
	}
	sub.registered = false
}

// Subscribe returns the current scrollback and a live output channel. The ring
// snapshot and subscriber registration happen under one lock, so no output is
// lost or duplicated between replay and streaming.
func (s *Session) Subscribe() (*Subscription, []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()

	scrollback := s.ring.Bytes()
	ch := make(chan []byte, subscriberBuffer)
	sub := &Subscription{session: s, ch: ch}
	if s.status == StatusExited {
		close(ch)
		return sub, scrollback
	}
	sub.id = s.nextSub
	s.nextSub++
	s.subs[sub.id] = ch
	sub.registered = true
	return sub, scrollback
}

func (s *Session) appendOutput(p []byte) {
	if len(p) == 0 {
		return
	}
	// Copy once: the read buffer is reused by the reader goroutine, but the
	// same immutable chunk is shared with every subscriber.
	data := append([]byte(nil), p...)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.ring.Write(data)
	for _, ch := range s.subs {
		select {
		case ch <- data:
		default:
			// A stalled client must not block the shell. Dropping a chunk is
			// preferable to deadlocking the session; the scrollback ring still
			// has the recent output for the next reconnect.
		}
	}
}

func (s *Session) markExited(exitCode int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == StatusExited {
		return
	}
	s.status = StatusExited
	s.exitCode = exitCode
	for id, ch := range s.subs {
		delete(s.subs, id)
		close(ch)
	}
	close(s.done)
}

// ringBuffer keeps at most max bytes, discarding the oldest output.
type ringBuffer struct {
	max int
	buf []byte
}

func newRingBuffer(max int) *ringBuffer {
	return &ringBuffer{max: max}
}

func (r *ringBuffer) Write(p []byte) {
	if len(p) == 0 || r.max <= 0 {
		return
	}
	if len(p) >= r.max {
		r.buf = append(r.buf[:0], p[len(p)-r.max:]...)
		return
	}
	if overflow := len(r.buf) + len(p) - r.max; overflow > 0 {
		copy(r.buf, r.buf[overflow:])
		r.buf = r.buf[:len(r.buf)-overflow]
	}
	r.buf = append(r.buf, p...)
}

func (r *ringBuffer) Bytes() []byte {
	if len(r.buf) == 0 {
		return nil
	}
	out := make([]byte, len(r.buf))
	copy(out, r.buf)
	return out
}
