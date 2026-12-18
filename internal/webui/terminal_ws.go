package webui

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/coder/websocket"
	"github.com/ThinTake/sandboxd/internal/terminal"
)

// clientControl is a text frame sent by the browser.
type clientControl struct {
	Type string `json:"type"`
	Cols uint16 `json:"cols,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
}

// serverControl is a text frame sent by the server.
type serverControl struct {
	Type string `json:"type"`
	Code int    `json:"code"`
}

const (
	// coder/websocket's default per-message read limit is 32 KiB. Output is
	// chunked below that so the 64 KiB scrollback replay and large bursts are
	// accepted by unmodified browser clients.
	wsWriteChunkSize = 16 * 1024
	// Allow generous pastes from the browser on the stdin side.
	wsReadLimit = 1 << 20
)

// handleTerminalWS upgrades GET /api/v1/terminals/{id}/ws.
//
// Authentication is handled by the RequireAuth wrapper around the route.
// Browsers cannot attach an Authorization header to a WebSocket handshake, so
// the UI relies on the HMAC session cookie minted by /api/v1/auth/login.
//
// Origin checking is left at coder/websocket's secure default: the request
// host is allowed (same-origin UI) and requests without an Origin header are
// accepted (non-browser clients and tests). Cross-origin embedders can opt in
// through Options.OriginPatterns; InsecureSkipVerify is never enabled by the
// daemon itself.
func (a *API) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	session, ok := a.terminals.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "terminal session not found")
		return
	}

	conn, err := websocket.Accept(w, r, &a.acceptOptions)
	if err != nil {
		// Accept has already written an HTTP error response.
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(wsReadLimit)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	subscription, scrollback := session.Subscribe()
	defer subscription.Close()

	// Reader: client binary frames are raw stdin; text frames are control.
	go func() {
		defer cancel()
		for {
			messageType, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			switch messageType {
			case websocket.MessageBinary:
				if _, err := session.Write(data); err != nil {
					return
				}
			case websocket.MessageText:
				var control clientControl
				if err := json.Unmarshal(data, &control); err != nil {
					continue
				}
				if control.Type == "resize" && control.Cols > 0 && control.Rows > 0 {
					if err := session.Resize(control.Cols, control.Rows); err != nil {
						// Resize can fail once the shell has exited; keep the
						// connection alive so the exit frame still arrives.
						continue
					}
				}
			}
		}
	}()

	// Writer (this goroutine): replay scrollback, then stream live output. All
	// writes happen here, satisfying coder/websocket's single-writer rule.
	if err := writeBinary(ctx, conn, scrollback); err != nil {
		return
	}

	for {
		select {
		case chunk, open := <-subscription.C():
			if !open {
				a.sendExitFrame(ctx, conn, session)
				return
			}
			if err := writeBinary(ctx, conn, chunk); err != nil {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// writeBinary emits data in frames smaller than coder/websocket's default
// 32 KiB client read limit. A single logical output burst may span frames;
// xterm.js concatenates them.
func writeBinary(ctx context.Context, conn *websocket.Conn, data []byte) error {
	for len(data) > 0 {
		n := len(data)
		if n > wsWriteChunkSize {
			n = wsWriteChunkSize
		}
		if err := conn.Write(ctx, websocket.MessageBinary, data[:n]); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func (a *API) sendExitFrame(ctx context.Context, conn *websocket.Conn, session *terminal.Session) {
	code := 0
	if info := session.Info(); info.ExitCode != nil {
		code = *info.ExitCode
	}
	payload, err := json.Marshal(serverControl{Type: "exit", Code: code})
	if err != nil {
		return
	}
	_ = conn.Write(ctx, websocket.MessageText, payload)
}
