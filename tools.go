//go:build tools

// Package tools pins dependencies that later phases import. Building with
// `-tags tools` compiles them; `go mod tidy` keeps them in go.mod/go.sum.
package tools

import (
	_ "github.com/coder/websocket"
	_ "github.com/creack/pty"
)
