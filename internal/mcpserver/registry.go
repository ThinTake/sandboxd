// Package mcpserver wires the sandboxd MCP server: it owns the go-sdk server,
// registers the tool groups enabled by configuration, and exposes the
// Streamable HTTP handler used by the daemon.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolGroup is a cohesive set of MCP tools (for example files, shell, or code)
// that can be enabled or disabled as a unit.
//
// Register adds the group's tools to s. It is called at most once per group,
// and only when the group is enabled. Shutdown releases any resources the group
// owns; it is called at most once, and only for groups that were registered.
type ToolGroup interface {
	Name() string
	Register(s *mcp.Server) error
	Shutdown(ctx context.Context) error
}

// GroupSpec pairs a ToolGroup with its configuration-derived enable flag.
type GroupSpec struct {
	Group   ToolGroup
	Enabled bool
}

// Registry holds named tool groups together with their enabled flags.
//
// Enabled flags are read when RegisterAll runs. Groups that are disabled at
// that point are never registered and therefore never appear in tools/list.
type Registry struct {
	mu      sync.Mutex
	entries map[string]*registryEntry
	order   []string
}

type registryEntry struct {
	group      ToolGroup
	enabled    bool
	registered bool
	shutdown   bool
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{entries: make(map[string]*registryEntry)}
}

// Add registers group under its Name with the given enabled flag. Names must be
// unique and non-empty. Add is intended for startup wiring; call it before
// RegisterAll.
func (r *Registry) Add(group ToolGroup, enabled bool) error {
	if group == nil {
		return errors.New("mcpserver: cannot add a nil tool group")
	}
	name := strings.TrimSpace(group.Name())
	if name == "" {
		return errors.New("mcpserver: tool group name must not be empty")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = make(map[string]*registryEntry)
	}
	if _, exists := r.entries[name]; exists {
		return fmt.Errorf("mcpserver: tool group %q is already registered", name)
	}
	r.entries[name] = &registryEntry{group: group, enabled: enabled}
	r.order = append(r.order, name)
	return nil
}

// SetEnabled changes the enabled flag of an existing group. It must be called
// before RegisterAll: once a group is registered its tools cannot be removed
// from the SDK server, so changing its flag afterwards is an error.
func (r *Registry) SetEnabled(name string, enabled bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry, ok := r.entries[name]
	if !ok {
		return fmt.Errorf("mcpserver: unknown tool group %q", name)
	}
	if entry.registered {
		return fmt.Errorf("mcpserver: tool group %q is already registered", name)
	}
	entry.enabled = enabled
	return nil
}

// Enabled reports whether the named group is enabled. Unknown groups report
// false.
func (r *Registry) Enabled(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[name]
	return ok && entry.enabled
}

// Names returns the configured group names in registration order.
func (r *Registry) Names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.order...)
}

// RegisterAll registers every enabled group on s in the order the groups were
// added. Disabled groups are skipped, and already-registered groups are not
// registered again.
func (r *Registry) RegisterAll(s *mcp.Server) error {
	if s == nil {
		return errors.New("mcpserver: cannot register tool groups on a nil server")
	}

	r.mu.Lock()
	names := append([]string(nil), r.order...)
	r.mu.Unlock()

	for _, name := range names {
		r.mu.Lock()
		entry, ok := r.entries[name]
		if !ok || !entry.enabled || entry.registered {
			r.mu.Unlock()
			continue
		}
		group := entry.group
		r.mu.Unlock()

		if err := group.Register(s); err != nil {
			return fmt.Errorf("mcpserver: register tool group %q: %w", name, err)
		}

		r.mu.Lock()
		entry.registered = true
		r.mu.Unlock()
	}
	return nil
}

// Shutdown calls Shutdown on every registered group, in reverse registration
// order, and joins any errors. It is safe to call more than once; each group is
// shut down at most once.
func (r *Registry) Shutdown(ctx context.Context) error {
	if r == nil {
		return nil
	}

	r.mu.Lock()
	entries := make([]*registryEntry, 0, len(r.order))
	for i := len(r.order) - 1; i >= 0; i-- {
		entry := r.entries[r.order[i]]
		if entry == nil || !entry.registered || entry.shutdown {
			continue
		}
		entry.shutdown = true
		entries = append(entries, entry)
	}
	r.mu.Unlock()

	var errs []error
	for _, entry := range entries {
		if err := entry.group.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("mcpserver: shutdown tool group %q: %w", entry.group.Name(), err))
		}
	}
	return errors.Join(errs...)
}
