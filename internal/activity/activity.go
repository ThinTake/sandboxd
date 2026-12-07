// Package activity stores a short, in-memory feed of MCP activity events
// (tool calls and client connections) for the web UI Monitor panel.
//
// The store is a mutex-guarded ring buffer capped at 500 events. Sequence
// numbers are monotonically increasing (starting at 1) and are never reused,
// including after Clear or eviction, so clients can poll with a `since`
// cursor. Nothing is persisted: a restart starts an empty feed.
package activity

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Event kinds recorded in the feed.
const (
	KindToolStarted     = "tool.started"
	KindToolCompleted   = "tool.completed"
	KindToolFailed      = "tool.failed"
	KindClientConnected = "client.connected"
)

// Event statuses.
const (
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
)

// DefaultCapacity is the ring-buffer size used by NewStore.
const DefaultCapacity = 500

// maxClientSessions bounds the session-id -> client-label map. When it is
// exceeded an arbitrary entry is dropped; real deployments hold a handful of
// MCP sessions, so this is only a safety valve against unbounded growth.
const maxClientSessions = 1024

// Event is one entry in the activity feed. The JSON field names are the API
// contract shared with the web UI; all fields are always present (zero values
// where unset) so consumers never have to probe for missing keys.
type Event struct {
	Seq           uint64    `json:"seq"`
	ID            string    `json:"id"`
	Time          time.Time `json:"time"`
	Kind          string    `json:"kind"`
	Tool          string    `json:"tool"`
	Client        string    `json:"client"`
	ArgsSummary   string    `json:"args_summary"`
	Status        string    `json:"status"`
	DurationMS    int64     `json:"duration_ms"`
	Error         string    `json:"error"`
	ResultSummary string    `json:"result_summary"`
}

// Store is a concurrency-safe in-memory ring buffer of activity events plus
// the MCP session-id -> client-label map learned from `initialize` requests.
type Store struct {
	mu       sync.Mutex
	buf      []Event // ring storage, len == capacity
	head     int     // index of the oldest event when size == capacity
	size     int     // number of buffered events
	capacity int
	nextSeq  uint64 // last assigned sequence number (0 = none yet)
	clients  map[string]string
}

// NewStore builds a Store with the default capacity (500).
func NewStore() *Store {
	return NewStoreWithCapacity(DefaultCapacity)
}

// NewStoreWithCapacity builds a Store holding at most capacity events.
// Capacities above DefaultCapacity are clamped to it; values <= 0 mean the
// default.
func NewStoreWithCapacity(capacity int) *Store {
	if capacity <= 0 || capacity > DefaultCapacity {
		capacity = DefaultCapacity
	}
	return &Store{
		buf:      make([]Event, capacity),
		capacity: capacity,
		clients:  make(map[string]string),
	}
}

// appendLocked assigns the next sequence number and inserts ev into the ring.
// Callers must hold s.mu.
func (s *Store) appendLocked(ev Event) Event {
	s.nextSeq++
	ev.Seq = s.nextSeq
	if s.size < s.capacity {
		s.buf[(s.head+s.size)%s.capacity] = ev
		s.size++
	} else {
		s.buf[s.head] = ev
		s.head = (s.head + 1) % s.capacity
	}
	return ev
}

// atLocked returns the i-th event in chronological order (0 = oldest).
// Callers must hold s.mu and keep i < s.size.
func (s *Store) atLocked(i int) Event {
	return s.buf[(s.head+i)%s.capacity]
}

// RecordStart records a tool.started event (status "running") and returns
// the call id that RecordComplete expects. The id is derived from the
// started event's sequence number, so it is unique for the life of the store.
func (s *Store) RecordStart(tool, client, argsSummary string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ev := Event{
		ID:          fmt.Sprintf("call-%d", s.nextSeq+1),
		Time:        time.Now().UTC(),
		Kind:        KindToolStarted,
		Tool:        tool,
		Client:      client,
		ArgsSummary: argsSummary,
		Status:      StatusRunning,
	}
	s.appendLocked(ev)
	return ev.ID
}

// RecordComplete records the terminal event for a call started with
// RecordStart: kind tool.completed for status "succeeded" and tool.failed
// otherwise. Tool, client, and args summary are copied from the started
// event when it is still buffered; if it was evicted or cleared, the
// completion event carries the given status/duration/error/result with
// empty tool/client/args metadata. The started event itself is left in the
// buffer untouched so clients can merge the pair by id.
func (s *Store) RecordComplete(id, status string, duration time.Duration, errText, resultSummary string) {
	kind := KindToolCompleted
	if status != StatusSucceeded {
		kind = KindToolFailed
		if status == "" {
			status = StatusFailed
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ev := Event{
		ID:            id,
		Time:          time.Now().UTC(),
		Kind:          kind,
		Status:        status,
		DurationMS:    duration.Milliseconds(),
		Error:         errText,
		ResultSummary: resultSummary,
	}
	for i := s.size - 1; i >= 0; i-- {
		if started := s.atLocked(i); started.ID == id && started.Kind == KindToolStarted {
			ev.Tool = started.Tool
			ev.Client = started.Client
			ev.ArgsSummary = started.ArgsSummary
			break
		}
	}
	s.appendLocked(ev)
}

// RecordClientConnected records a client.connected event for an MCP client
// that completed `initialize`. Tool is empty and args_summary carries the
// client label ("name version").
func (s *Store) RecordClientConnected(client string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appendLocked(Event{
		ID:          fmt.Sprintf("client-%d", s.nextSeq+1),
		Time:        time.Now().UTC(),
		Kind:        KindClientConnected,
		Client:      client,
		ArgsSummary: client,
	})
}

// BindClient associates an MCP session id with a client label so later
// requests on that session can be attributed. Empty session ids or labels
// are ignored.
func (s *Store) BindClient(sessionID, client string) {
	if sessionID == "" || client == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.clients) >= maxClientSessions {
		if _, exists := s.clients[sessionID]; !exists {
			for k := range s.clients {
				delete(s.clients, k)
				break
			}
		}
	}
	s.clients[sessionID] = client
}

// ClientForSession returns the client label bound to an MCP session id, or
// "" when unknown/absent.
func (s *Store) ClientForSession(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clients[sessionID]
}

// List returns events with seq > since in chronological order. When more
// than limit events match, only the newest limit are returned (still
// chronological) — a "newest window" so a fresh page load shows recent
// activity rather than the oldest buffered events. A limit <= 0 means the
// full buffer (at most the store capacity); limits above the capacity are
// clamped. The result is never nil.
func (s *Store) List(since uint64, limit int) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > s.capacity {
		limit = s.capacity
	}
	matched := make([]Event, 0, s.size)
	for i := 0; i < s.size; i++ {
		if ev := s.atLocked(i); ev.Seq > since {
			matched = append(matched, ev)
		}
	}
	if len(matched) > limit {
		matched = matched[len(matched)-limit:]
	}
	return matched
}

// Clear empties the buffer and the client-session map. Sequence numbers
// keep increasing afterwards; they are never reused.
func (s *Store) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.buf {
		s.buf[i] = Event{}
	}
	s.head = 0
	s.size = 0
	s.clients = make(map[string]string)
}

// Count returns the number of events currently buffered.
func (s *Store) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.size
}

// LatestSeq returns the most recently assigned sequence number, or 0 when
// nothing has been recorded yet. It does not decrease on Clear.
func (s *Store) LatestSeq() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nextSeq
}

// truncateRunes shortens s to at most max runes, appending a "…(N chars)"
// suffix (N = original rune count) when it had to cut. The suffix is not
// counted against max, so the result may exceed max by the suffix length.
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + fmt.Sprintf("…(%d chars)", len(runes))
}

// SummarizeArguments renders tool-call arguments as sorted key=value pairs
// for the activity feed. String values are truncated to 200 runes, other
// values are JSON-rendered and likewise truncated, and the whole summary is
// capped at ~500 runes. Only argument names/values are used — never headers
// or credentials — and full payloads are never retained.
func SummarizeArguments(arguments []byte) string {
	arguments = []byte(strings.TrimSpace(string(arguments)))
	if len(arguments) == 0 || string(arguments) == "null" {
		return ""
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(arguments, &raw); err != nil {
		return truncateRunes(string(arguments), 500)
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+renderArgumentValue(raw[k]))
	}
	return truncateRunes(strings.Join(pairs, " "), 500)
}

// renderArgumentValue renders one argument value for the summary: strings
// verbatim (truncated), everything else as compact JSON (truncated).
func renderArgumentValue(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return truncateRunes(s, 200)
	}
	return truncateRunes(string(raw), 200)
}
