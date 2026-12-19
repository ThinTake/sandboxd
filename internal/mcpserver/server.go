package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// ImplementationName is advertised to MCP clients during initialize.
	ImplementationName = "sandboxd"
	// ImplementationVersion is advertised to MCP clients during initialize.
	ImplementationVersion = "1.0.4"
	// Endpoint is the HTTP path serving the Streamable HTTP transport.
	Endpoint = "/mcp"

	defaultSessionTimeout = 30 * time.Minute
)

// Server owns the go-sdk MCP server and the registry that populated it.
type Server struct {
	sdk      *mcp.Server
	registry *Registry
}

// New builds an MCP server and registers every enabled group. Disabled groups
// are not registered, so their tools do not appear in tools/list.
func New(groups []GroupSpec) (*Server, error) {
	registry := NewRegistry()
	for _, spec := range groups {
		if err := registry.Add(spec.Group, spec.Enabled); err != nil {
			return nil, err
		}
	}

	sdk := mcp.NewServer(&mcp.Implementation{
		Name:    ImplementationName,
		Version: ImplementationVersion,
	}, nil)

	if err := registry.RegisterAll(sdk); err != nil {
		// Group registration is part of construction; release anything that
		// was already registered before returning the error.
		_ = registry.Shutdown(context.Background())
		return nil, fmt.Errorf("configure mcp server: %w", err)
	}

	return &Server{sdk: sdk, registry: registry}, nil
}

// Handler returns the Streamable HTTP handler for this server, wrapped with
// cross-origin protection and idle session expiration. Callers are responsible
// for wrapping it in authentication before mounting it.
func (s *Server) Handler() http.Handler {
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return s.sdk
	}, &mcp.StreamableHTTPOptions{
		SessionTimeout: defaultSessionTimeout,
	})
	return http.NewCrossOriginProtection().Handler(h)
}

// MCP exposes the underlying go-sdk server, primarily for tests and for later
// phases that need to add groups after construction.
func (s *Server) MCP() *mcp.Server { return s.sdk }

// Registry exposes the tool-group registry.
func (s *Server) Registry() *Registry { return s.registry }

// Shutdown releases resources owned by registered tool groups.
func (s *Server) Shutdown(ctx context.Context) error {
	if s == nil || s.registry == nil {
		return nil
	}
	return s.registry.Shutdown(ctx)
}
