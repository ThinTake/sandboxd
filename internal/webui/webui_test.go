package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ThinTake/sandboxd/internal/auth"
	"github.com/ThinTake/sandboxd/internal/terminal"
	"github.com/ThinTake/sandboxd/internal/tools/files"
)

const (
	webuiTestKey = "webui-test-key"
	webuiTimeout = 25 * time.Second
)

type testEnv struct {
	api       *API
	manager   *terminal.Manager
	server    *httptest.Server
	workspace string
}

func testShellBin(t *testing.T) string {
	t.Helper()
	if shell := os.Getenv("SANDBOX_TEST_SHELL"); shell != "" {
		return shell
	}
	if runtime.GOOS == "windows" {
		// Prefer Git Bash: it is a native Windows process tree, so tests do
		// not depend on the WSL service and its taskkill cleanup is complete.
		for _, candidate := range []string{
			`C:\Program Files\Git\bin\bash.exe`,
			`C:\Program Files\Git\usr\bin\bash.exe`,
		} {
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
	} else if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	if shell, err := exec.LookPath("bash"); err == nil {
		return shell
	}
	t.Skip("bash is not available on this host")
	return ""
}

func newTestEnv(t *testing.T, maxTabs int, allowExternal bool) *testEnv {
	t.Helper()
	return newTestEnvWithUploadLimit(t, maxTabs, allowExternal, 0)
}

// newTestEnvWithUploadLimit is newTestEnv with a per-file upload cap
// (0 = unlimited).
func newTestEnvWithUploadLimit(t *testing.T, maxTabs int, allowExternal bool, maxUploadBytes int64) *testEnv {
	t.Helper()
	workspace := t.TempDir()
	manager := terminal.NewManager(terminal.Options{
		ShellBin:           testShellBin(t),
		WorkspaceDir:       workspace,
		AllowExternalPaths: allowExternal,
		MaxTabs:            maxTabs,
	})
	api, err := New(Options{
		Terminals:      manager,
		PathGuard:      files.NewPathGuard(workspace, allowExternal),
		MaxUploadBytes: maxUploadBytes,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	bearer, err := auth.NewBearerAuthenticator([]string{webuiTestKey})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/auth/login", bearer.LoginHandler())
	api.Register(mux, func(next http.Handler) http.Handler {
		return auth.RequireAuth(bearer, next)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), webuiTimeout)
		defer cancel()
		if err := manager.Shutdown(ctx); err != nil {
			t.Logf("manager shutdown: %v", err)
		}
	})
	return &testEnv{api: api, manager: manager, server: server, workspace: workspace}
}

func (e *testEnv) request(t *testing.T, method, path string, body io.Reader, contentType string, authenticated bool) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, e.server.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if authenticated {
		req.Header.Set("Authorization", "Bearer "+webuiTestKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func (e *testEnv) requestJSON(t *testing.T, method, path string, payload any) *http.Response {
	t.Helper()
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(data)
	}
	return e.request(t, method, path, body, "application/json", true)
}

func decodeResponse[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	var value T
	if err := json.NewDecoder(resp.Body).Decode(&value); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return value
}

func (e *testEnv) createTerminal(t *testing.T, title, cwd string) terminal.Info {
	t.Helper()
	resp := e.requestJSON(t, http.MethodPost, "/api/v1/terminals", map[string]string{"title": title, "cwd": cwd})
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /terminals status = %d, want 201: %s", resp.StatusCode, body)
	}
	return decodeResponse[terminal.Info](t, resp)
}

func (e *testEnv) listTerminals(t *testing.T) []terminal.Info {
	t.Helper()
	resp := e.request(t, http.MethodGet, "/api/v1/terminals", nil, "", true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /terminals status = %d, want 200", resp.StatusCode)
	}
	body := decodeResponse[struct {
		Terminals []terminal.Info `json:"terminals"`
	}](t, resp)
	return body.Terminals
}

func (e *testEnv) dialTerminal(t *testing.T, id string) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(e.server.URL, "http") + "/api/v1/terminals/" + url.PathEscape(id) + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), webuiTimeout)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + webuiTestKey}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial %s: %v (status %d)", wsURL, err, status)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func readBinaryUntil(t *testing.T, conn *websocket.Conn, needle string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), webuiTimeout)
	defer cancel()
	var collected strings.Builder
	for {
		messageType, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read websocket while waiting for %q: %v; output: %q", needle, err, collected.String())
		}
		if messageType != websocket.MessageBinary {
			continue
		}
		collected.Write(data)
		if strings.Contains(collected.String(), needle) {
			return collected.String()
		}
	}
}

func writeStdin(t *testing.T, conn *websocket.Conn, input string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), webuiTimeout)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageBinary, []byte(input)); err != nil {
		t.Fatalf("write stdin: %v", err)
	}
}

func writeResize(t *testing.T, conn *websocket.Conn, cols, rows uint16) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"type": "resize", "cols": cols, "rows": rows})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), webuiTimeout)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, payload); err != nil {
		t.Fatalf("write resize: %v", err)
	}
}

func TestTerminalRESTLifecycleAndCap(t *testing.T) {
	env := newTestEnv(t, 3, false)

	first := env.createTerminal(t, "first", "")
	if first.Title != "first" || first.Status != terminal.StatusRunning {
		t.Fatalf("first = %+v, want title first and running", first)
	}
	second := env.createTerminal(t, "", "")
	if second.Title == "" {
		t.Fatal("default title is empty")
	}
	third := env.createTerminal(t, "third", env.workspace)
	if len(env.listTerminals(t)) != 3 {
		t.Fatalf("list length = %d, want 3", len(env.listTerminals(t)))
	}

	// Cap: 4th creation is rejected with 429 and a clear error.
	resp := env.requestJSON(t, http.MethodPost, "/api/v1/terminals", map[string]string{"title": "overflow"})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("POST over cap status = %d, want 429", resp.StatusCode)
	}
	if body, _ := io.ReadAll(resp.Body); !strings.Contains(string(body), "limit") {
		t.Fatalf("over-cap body = %q, want a limit error", body)
	}

	renamed := env.requestJSON(t, http.MethodPatch, "/api/v1/terminals/"+first.ID, map[string]string{"title": "renamed"})
	if renamed.StatusCode != http.StatusOK {
		t.Fatalf("PATCH status = %d, want 200", renamed.StatusCode)
	}
	if info := decodeResponse[terminal.Info](t, renamed); info.Title != "renamed" {
		t.Fatalf("renamed title = %q", info.Title)
	}

	for _, id := range []string{"missing-id", ""} {
		if id == "" {
			continue
		}
		if resp := env.requestJSON(t, http.MethodPatch, "/api/v1/terminals/"+id, map[string]string{"title": "x"}); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("PATCH unknown status = %d, want 404", resp.StatusCode)
		}
		if resp := env.request(t, http.MethodDelete, "/api/v1/terminals/"+id, nil, "", true); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("DELETE unknown status = %d, want 404", resp.StatusCode)
		}
	}

	if resp := env.request(t, http.MethodDelete, "/api/v1/terminals/"+first.ID, nil, "", true); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", resp.StatusCode)
	}
	if got := len(env.listTerminals(t)); got != 2 {
		t.Fatalf("list after delete = %d, want 2", got)
	}
	_ = second
	_ = third

	// A cwd outside the workspace is rejected when external paths are off.
	outside := t.TempDir()
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/terminals", map[string]string{"cwd": outside})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST with external cwd status = %d, want 400", resp.StatusCode)
	}
}

func TestThreeIndependentShellSessions(t *testing.T) {
	env := newTestEnv(t, 3, false)

	sessions := []terminal.Info{
		env.createTerminal(t, "one", ""),
		env.createTerminal(t, "two", ""),
		env.createTerminal(t, "three", ""),
	}
	// Compute each marker in the shell so a real PTY's input echo cannot
	// satisfy the assertion without the command actually running.
	base := 700000 + int(time.Now().UnixNano()%10000)
	markers := []string{
		fmt.Sprintf("SESSION-ONE-%d", base+1),
		fmt.Sprintf("SESSION-TWO-%d", base+2),
		fmt.Sprintf("SESSION-THREE-%d", base+3),
	}
	commands := []string{
		fmt.Sprintf("printf 'SESSION-ONE-%%s\\n' \"$((%d+1))\"\n", base),
		fmt.Sprintf("printf 'SESSION-TWO-%%s\\n' \"$((%d+2))\"\n", base),
		fmt.Sprintf("printf 'SESSION-THREE-%%s\\n' \"$((%d+3))\"\n", base),
	}

	conns := make([]*websocket.Conn, len(sessions))
	for i, session := range sessions {
		conns[i] = env.dialTerminal(t, session.ID)
		writeStdin(t, conns[i], commands[i])
	}

	for i, conn := range conns {
		output := readBinaryUntil(t, conn, markers[i])
		for j, other := range markers {
			if i != j && strings.Contains(output, other) {
				t.Fatalf("session %d output contains session %d marker %q: %q", i, j, other, output)
			}
		}
	}

	infos := env.listTerminals(t)
	if len(infos) != 3 {
		t.Fatalf("list length = %d, want 3", len(infos))
	}
	for _, info := range infos {
		if info.Status != terminal.StatusRunning {
			t.Errorf("session %s status = %q, want running", info.ID, info.Status)
		}
	}
}

func TestReconnectReplaysScrollbackAndKeepsShell(t *testing.T) {
	env := newTestEnv(t, 1, false)
	session := env.createTerminal(t, "", "")

	first := env.dialTerminal(t, session.ID)
	base := 710000 + int(time.Now().UnixNano()%10000)
	marker := fmt.Sprintf("before-disconnect-%d", base+1)
	writeStdin(t, first, fmt.Sprintf("printf 'before-disconnect-%%s\\n' \"$((%d+1))\"\n", base))
	readBinaryUntil(t, first, marker)
	_ = first.CloseNow()

	// Reconnect: the scrollback replay must contain the earlier output.
	second := env.dialTerminal(t, session.ID)
	replayed := readBinaryUntil(t, second, marker)
	if !strings.Contains(replayed, marker) {
		t.Fatalf("replayed output = %q, want %q", replayed, marker)
	}

	// The shell is still alive and accepts a new command.
	next := fmt.Sprintf("after-reconnect-%d", base+2)
	writeStdin(t, second, fmt.Sprintf("printf 'after-reconnect-%%s\\n' \"$((%d+2))\"\n", base))
	readBinaryUntil(t, second, next)

	infos := env.listTerminals(t)
	if len(infos) != 1 || infos[0].Status != terminal.StatusRunning {
		t.Fatalf("session after reconnect = %+v, want one running session", infos)
	}
}

func TestReconnectReplaysLargeScrollback(t *testing.T) {
	env := newTestEnv(t, 1, false)
	session := env.createTerminal(t, "", "")

	first := env.dialTerminal(t, session.ID)
	base := 720000 + int(time.Now().UnixNano()%10000)
	tail := fmt.Sprintf("large-tail-%d", base+1)
	// ~40 KiB of output plus a unique tail marker. The scrollback ring is
	// 64 KiB, so the whole burst must replay on reconnect in frames small
	// enough for coder/websocket's default 32 KiB read limit. The marker is
	// computed in the shell so a real PTY's input echo cannot satisfy the
	// assertion before the burst actually runs.
	command := fmt.Sprintf("head -c 40000 /dev/zero | tr '\\0' 'A'; printf '\\nlarge-tail-%%s\\n' \"$((%d+1))\"\n", base)
	writeStdin(t, first, command)
	readBinaryUntil(t, first, tail)
	_ = first.CloseNow()

	second := env.dialTerminal(t, session.ID)
	replayed := readBinaryUntil(t, second, tail)
	if len(replayed) < 40000 {
		t.Fatalf("replayed %d bytes, want at least 40000", len(replayed))
	}
	if strings.Count(replayed, tail) < 1 {
		t.Fatalf("replayed output missing tail marker %q", tail)
	}
}

func TestResizeControlFrameUpdatesSessionState(t *testing.T) {
	env := newTestEnv(t, 1, false)
	session := env.createTerminal(t, "", "")
	conn := env.dialTerminal(t, session.ID)

	writeResize(t, conn, 132, 43)

	deadline := time.Now().Add(webuiTimeout)
	for {
		live, ok := env.manager.Get(session.ID)
		if !ok {
			t.Fatal("session disappeared")
		}
		info := live.Info()
		if info.Cols == 132 && info.Rows == 43 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("session size = %dx%d, want 132x43", info.Cols, info.Rows)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// The control frame must not disturb the data stream. Compute the marker
	// in the shell so PTY input echo cannot satisfy it on its own.
	base := 730000 + int(time.Now().UnixNano()%10000)
	marker := fmt.Sprintf("after-resize-%d", base+1)
	writeStdin(t, conn, fmt.Sprintf("printf 'after-resize-%%s\\n' \"$((%d+1))\"\n", base))
	readBinaryUntil(t, conn, marker)
}

func TestTerminalExitFrameAndExitedState(t *testing.T) {
	env := newTestEnv(t, 1, false)
	session := env.createTerminal(t, "", "")
	conn := env.dialTerminal(t, session.ID)

	writeStdin(t, conn, "exit 7\n")

	ctx, cancel := context.WithTimeout(context.Background(), webuiTimeout)
	defer cancel()
	var exit serverControl
	for {
		messageType, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read exit frame: %v", err)
		}
		if messageType != websocket.MessageText {
			continue
		}
		if err := json.Unmarshal(data, &exit); err != nil {
			t.Fatalf("decode control frame %q: %v", data, err)
		}
		if exit.Type == "exit" {
			break
		}
	}
	if exit.Code != 7 {
		t.Fatalf("exit code = %d, want 7", exit.Code)
	}

	infos := env.listTerminals(t)
	if len(infos) != 1 {
		t.Fatalf("list length = %d, want 1", len(infos))
	}
	if infos[0].Status != terminal.StatusExited || infos[0].ExitCode == nil || *infos[0].ExitCode != 7 {
		t.Fatalf("exited session = %+v, want exited with code 7", infos[0])
	}
}

func TestTerminalWSWithSessionCookie(t *testing.T) {
	env := newTestEnv(t, 1, false)
	session := env.createTerminal(t, "", "")

	// This mirrors the browser: log in over HTTP, then attach the session
	// cookie to the WebSocket handshake (browsers cannot set Authorization).
	login := env.request(t, http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"api_key":"`+webuiTestKey+`"}`), "application/json", false)
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200", login.StatusCode)
	}
	var cookie *http.Cookie
	for _, candidate := range login.Cookies() {
		if candidate.Name == auth.DefaultCookieName {
			cookie = candidate
		}
	}
	if cookie == nil {
		t.Fatalf("login cookies = %v, want %s", login.Cookies(), auth.DefaultCookieName)
	}

	wsURL := "ws" + strings.TrimPrefix(env.server.URL, "http") + "/api/v1/terminals/" + session.ID + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), webuiTimeout)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": {cookie.Name + "=" + cookie.Value}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("cookie-authenticated dial: %v (status %d)", err, status)
	}
	defer conn.CloseNow()

	base := 740000 + int(time.Now().UnixNano()%10000)
	marker := fmt.Sprintf("cookie-ws-%d", base+1)
	writeStdin(t, conn, fmt.Sprintf("printf 'cookie-ws-%%s\\n' \"$((%d+1))\"\n", base))
	readBinaryUntil(t, conn, marker)
}

func TestTerminalWSRejectsCrossOrigin(t *testing.T) {
	env := newTestEnv(t, 1, false)
	session := env.createTerminal(t, "", "")

	wsURL := "ws" + strings.TrimPrefix(env.server.URL, "http") + "/api/v1/terminals/" + session.ID + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), webuiTimeout)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization": {"Bearer " + webuiTestKey},
			"Origin":        {"http://evil.example"},
		},
	})
	if err == nil {
		_ = conn.CloseNow()
		t.Fatal("cross-origin websocket dial succeeded, want rejection")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status = %v, want 403", resp)
	}
}

func TestTerminalUnknownIDReturns404(t *testing.T) {
	env := newTestEnv(t, 1, false)
	wsURL := "ws" + strings.TrimPrefix(env.server.URL, "http") + "/api/v1/terminals/nope/ws"
	ctx, cancel := context.WithTimeout(context.Background(), webuiTimeout)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + webuiTestKey}},
	})
	if err == nil {
		_ = conn.CloseNow()
		t.Fatal("dial unknown terminal succeeded, want 404")
	}
	if resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown terminal status = %v, want 404", resp)
	}
}

func TestTerminalRoutesRequireAuth(t *testing.T) {
	env := newTestEnv(t, 1, false)
	if resp := env.request(t, http.MethodGet, "/api/v1/terminals", nil, "", false); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list status = %d, want 401", resp.StatusCode)
	}
	if resp := env.request(t, http.MethodPost, "/api/v1/terminals", strings.NewReader("{}"), "application/json", false); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create status = %d, want 401", resp.StatusCode)
	}
}

func multipartUpload(t *testing.T, filename, content string) (io.Reader, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return &body, writer.FormDataContentType()
}

func writeWorkspaceFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFilesListReadWrite(t *testing.T) {
	env := newTestEnv(t, 1, false)
	file := filepath.Join(env.workspace, "hello.txt")
	writeWorkspaceFile(t, file, "hello world\n")

	resp := env.request(t, http.MethodGet, "/api/v1/files?path=", nil, "", true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d, want 200", resp.StatusCode)
	}
	listing := decodeResponse[struct {
		Path    string      `json:"path"`
		Entries []fileEntry `json:"entries"`
	}](t, resp)
	if len(listing.Entries) != 1 || listing.Entries[0].Name != "hello.txt" || listing.Entries[0].IsDir {
		t.Fatalf("entries = %+v, want hello.txt", listing.Entries)
	}
	if listing.Entries[0].Permissions == "" || listing.Entries[0].ModTime.IsZero() {
		t.Fatalf("entry metadata incomplete: %+v", listing.Entries[0])
	}

	resp = env.request(t, http.MethodGet, "/api/v1/files/content?path=hello.txt", nil, "", true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read status = %d, want 200", resp.StatusCode)
	}
	content := decodeResponse[fileContentResponse](t, resp)
	if content.Binary || content.Content != "hello world\n" {
		t.Fatalf("content = %+v, want text hello world", content)
	}

	resp = env.request(t, http.MethodPut, "/api/v1/files/content?path=hello.txt", strings.NewReader("saved text\n"), "text/plain", true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("write status = %d, want 200", resp.StatusCode)
	}
	saved, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(saved) != "saved text\n" {
		t.Fatalf("saved file = %q", saved)
	}

	resp = env.request(t, http.MethodGet, "/api/v1/files/content?path=hello.txt&download=1", nil, "", true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download status = %d, want 200", resp.StatusCode)
	}
	downloaded, _ := io.ReadAll(resp.Body)
	if string(downloaded) != "saved text\n" {
		t.Fatalf("download body = %q", downloaded)
	}
	if disposition := resp.Header.Get("Content-Disposition"); !strings.Contains(disposition, "attachment") {
		t.Fatalf("Content-Disposition = %q, want attachment", disposition)
	}

	// JSON body with base64 bytes is also accepted.
	resp = env.requestJSON(t, http.MethodPut, "/api/v1/files/content?path=hello.txt", map[string]string{
		"content":  "AAECAw==",
		"encoding": "base64",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("base64 write status = %d, want 200", resp.StatusCode)
	}
	binaryBytes, _ := os.ReadFile(file)
	if !bytes.Equal(binaryBytes, []byte{0, 1, 2, 3}) {
		t.Fatalf("binary file bytes = %v", binaryBytes)
	}

	// A text PUT must not silently clobber a binary file.
	resp = env.request(t, http.MethodPut, "/api/v1/files/content?path=hello.txt", strings.NewReader("text"), "text/plain", true)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("binary overwrite status = %d, want 409", resp.StatusCode)
	}
	resp = env.request(t, http.MethodPut, "/api/v1/files/content?path=hello.txt&force=1", strings.NewReader("forced"), "text/plain", true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("forced overwrite status = %d, want 200", resp.StatusCode)
	}
}

func TestFileWriteCreatesMissingParents(t *testing.T) {
	cases := []struct {
		name       string
		prepare    func(t *testing.T, workspace string)
		path       string
		body       string
		wantStatus int
		verify     func(t *testing.T, workspace string)
	}{
		{
			name:       "deeply nonexistent parents are created",
			path:       "a/b/c/file.txt",
			body:       "deep content\n",
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, workspace string) {
				t.Helper()
				for _, dir := range []string{"a", "a/b", "a/b/c"} {
					info, err := os.Stat(filepath.Join(workspace, filepath.FromSlash(dir)))
					if err != nil || !info.IsDir() {
						t.Fatalf("directory %s missing: info=%v err=%v", dir, info, err)
					}
				}
				data, err := os.ReadFile(filepath.Join(workspace, "a", "b", "c", "file.txt"))
				if err != nil {
					t.Fatal(err)
				}
				if string(data) != "deep content\n" {
					t.Fatalf("file content = %q", data)
				}
			},
		},
		{
			name: "new file in an existing directory still works",
			prepare: func(t *testing.T, workspace string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(workspace, "existing"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			path:       "existing/new.txt",
			body:       "fresh\n",
			wantStatus: http.StatusOK,
		},
		{
			name: "normal PUT overwriting an existing file still works",
			prepare: func(t *testing.T, workspace string) {
				t.Helper()
				writeWorkspaceFile(t, filepath.Join(workspace, "hello.txt"), "old\n")
			},
			path:       "hello.txt",
			body:       "new\n",
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, workspace string) {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(workspace, "hello.txt"))
				if err != nil {
					t.Fatal(err)
				}
				if string(data) != "new\n" {
					t.Fatalf("overwritten content = %q", data)
				}
			},
		},
		{
			name: "intermediate component is an existing file",
			prepare: func(t *testing.T, workspace string) {
				t.Helper()
				writeWorkspaceFile(t, filepath.Join(workspace, "blocker"), "keep me\n")
			},
			path:       "blocker/sub/file.txt",
			body:       "must not be written\n",
			wantStatus: http.StatusBadRequest,
			verify: func(t *testing.T, workspace string) {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(workspace, "blocker"))
				if err != nil {
					t.Fatal(err)
				}
				if string(data) != "keep me\n" {
					t.Fatalf("blocker file changed: %q", data)
				}
				// Any stat error (ENOENT, or ENOTDIR through the file) means
				// no partial directory was created; success would be a bug.
				if _, err := os.Stat(filepath.Join(workspace, "blocker", "sub")); err == nil {
					t.Fatal("partial write under blocker: blocker/sub was created")
				}
			},
		},
		{
			name: "direct parent is an existing file",
			prepare: func(t *testing.T, workspace string) {
				t.Helper()
				writeWorkspaceFile(t, filepath.Join(workspace, "afile"), "keep me too\n")
			},
			path:       "afile/file.txt",
			body:       "must not be written\n",
			wantStatus: http.StatusBadRequest,
			verify: func(t *testing.T, workspace string) {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(workspace, "afile"))
				if err != nil {
					t.Fatal(err)
				}
				if string(data) != "keep me too\n" {
					t.Fatalf("afile changed: %q", data)
				}
			},
		},
		{
			name: "deeper intermediate component is an existing file",
			prepare: func(t *testing.T, workspace string) {
				t.Helper()
				writeWorkspaceFile(t, filepath.Join(workspace, "x"), "keep x\n")
			},
			path:       "x/y/z/file.txt",
			body:       "must not be written\n",
			wantStatus: http.StatusBadRequest,
			verify: func(t *testing.T, workspace string) {
				t.Helper()
				if _, err := os.Stat(filepath.Join(workspace, "x", "y")); err == nil {
					t.Fatal("partial directories created under x: x/y was created")
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t, 1, false)
			if tc.prepare != nil {
				tc.prepare(t, env.workspace)
			}
			resp := env.request(t, http.MethodPut, "/api/v1/files/content?path="+tc.path,
				strings.NewReader(tc.body), "text/plain", true)
			if resp.StatusCode != tc.wantStatus {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("PUT %s status = %d, want %d: %s", tc.path, resp.StatusCode, tc.wantStatus, body)
			}
			if tc.wantStatus == http.StatusOK {
				// Round-trip through the read API as well as the disk checks.
				get := env.request(t, http.MethodGet, "/api/v1/files/content?path="+tc.path, nil, "", true)
				if get.StatusCode != http.StatusOK {
					body, _ := io.ReadAll(get.Body)
					t.Fatalf("GET %s status = %d: %s", tc.path, get.StatusCode, body)
				}
				content := decodeResponse[fileContentResponse](t, get)
				if content.Content != tc.body {
					t.Fatalf("round-tripped content = %q, want %q", content.Content, tc.body)
				}
			} else {
				_, _ = io.ReadAll(resp.Body)
			}
			if tc.verify != nil {
				tc.verify(t, env.workspace)
			}
		})
	}
}

func TestFilesMkdirAndUploadCreateMissingDirs(t *testing.T) {
	env := newTestEnv(t, 1, false)

	// Nested mkdir creates missing parents in one call.
	resp := env.requestJSON(t, http.MethodPost, "/api/v1/files/mkdir", map[string]string{"path": "nested/deep/dir"})
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("nested mkdir status = %d, want 201: %s", resp.StatusCode, body)
	}
	if info, err := os.Stat(filepath.Join(env.workspace, "nested", "deep", "dir")); err != nil || !info.IsDir() {
		t.Fatalf("nested directory missing: %v", err)
	}

	// Mkdir through an existing file is a 400 with nothing created.
	writeWorkspaceFile(t, filepath.Join(env.workspace, "afile"), "keep\n")
	if resp := env.requestJSON(t, http.MethodPost, "/api/v1/files/mkdir", map[string]string{"path": "afile/sub"}); resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("mkdir through file status = %d, want 400: %s", resp.StatusCode, body)
	}
	if data, err := os.ReadFile(filepath.Join(env.workspace, "afile")); err != nil || string(data) != "keep\n" {
		t.Fatalf("afile changed: %q, %v", data, err)
	}

	// Upload into a not-yet-existing directory creates it.
	body, contentType := multipartUpload(t, "up.txt", "uploaded into new dir")
	resp = env.request(t, http.MethodPost, "/api/v1/files/upload?path=fresh/uploads", body, contentType, true)
	if resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("upload to missing dir status = %d, want 201: %s", resp.StatusCode, respBody)
	}
	uploaded, err := os.ReadFile(filepath.Join(env.workspace, "fresh", "uploads", "up.txt"))
	if err != nil {
		t.Fatalf("uploaded file missing: %v", err)
	}
	if string(uploaded) != "uploaded into new dir" {
		t.Fatalf("uploaded content = %q", uploaded)
	}

	// Upload where the destination path exists as a file is a 400.
	body, contentType = multipartUpload(t, "up2.txt", "nope")
	if resp := env.request(t, http.MethodPost, "/api/v1/files/upload?path=afile", body, contentType, true); resp.StatusCode != http.StatusBadRequest {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("upload onto file status = %d, want 400: %s", resp.StatusCode, respBody)
	}
}

// TestFileUploadLargerThan64MiB guards the removal of the old 64 MiB
// multipart cap: a >64 MiB part must still stream to disk, with the right
// size and content. The body is generated through an io.Pipe (multipart
// writer fed from a small zero buffer) so the test never holds the whole
// file in memory.
func TestFileUploadLargerThan64MiB(t *testing.T) {
	env := newTestEnv(t, 1, false)
	const size = 70 << 20
	head := []byte("SANDBOXD-HEAD")
	tail := []byte("SANDBOXD-TAIL!")

	pr, pw := io.Pipe()
	writer := multipart.NewWriter(pw)
	writeErr := make(chan error, 1)
	go func() {
		writeErr <- func() error {
			part, err := writer.CreateFormFile("file", "large.bin")
			if err != nil {
				return err
			}
			if _, err := part.Write(head); err != nil {
				return err
			}
			remaining := int64(size - len(head) - len(tail))
			zeros := make([]byte, 64<<10)
			for remaining > 0 {
				chunk := int64(len(zeros))
				if chunk > remaining {
					chunk = remaining
				}
				if _, err := part.Write(zeros[:chunk]); err != nil {
					return err
				}
				remaining -= chunk
			}
			if _, err := part.Write(tail); err != nil {
				return err
			}
			return writer.Close()
		}()
		_ = pw.Close()
	}()

	start := time.Now()
	resp := env.request(t, http.MethodPost, "/api/v1/files/upload?path=big", pr, writer.FormDataContentType(), true)
	elapsed := time.Since(start)
	if err := <-writeErr; err != nil {
		t.Fatalf("write upload body: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("upload status = %d, want 201: %s", resp.StatusCode, respBody)
	}
	uploaded := decodeResponse[struct {
		Path  string      `json:"path"`
		Files []fileEntry `json:"files"`
	}](t, resp)
	if len(uploaded.Files) != 1 || uploaded.Files[0].Size != size {
		t.Fatalf("upload response files = %+v, want one %d-byte file", uploaded.Files, size)
	}
	t.Logf("uploaded %d MiB in %s", size>>20, elapsed)

	path := filepath.Join(env.workspace, "big", "large.bin")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("uploaded file missing: %v", err)
	}
	if info.Size() != size {
		t.Fatalf("uploaded file size = %d, want %d", info.Size(), size)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gotHead := make([]byte, len(head))
	if _, err := io.ReadFull(file, gotHead); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotHead, head) {
		t.Fatalf("first bytes = %q, want %q", gotHead, head)
	}
	if _, err := file.Seek(-int64(len(tail)), io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	gotTail := make([]byte, len(tail))
	if _, err := io.ReadFull(file, gotTail); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotTail, tail) {
		t.Fatalf("last bytes = %q, want %q", gotTail, tail)
	}
}

// TestFileUploadMaxSize checks the optional per-file cap: a file exactly at
// the limit is accepted (multipart overhead does not count), a file over it
// gets 413 naming the limit, and no partial destination remains on disk.
func TestFileUploadMaxSize(t *testing.T) {
	const limit = 1 << 20
	env := newTestEnvWithUploadLimit(t, 1, false, limit)

	// Exactly at the limit: still 201, proving the cap is per file and not a
	// total-body limit that multipart framing would eat into.
	atLimit := strings.Repeat("a", limit)
	body, contentType := multipartUpload(t, "at-limit.bin", atLimit)
	resp := env.request(t, http.MethodPost, "/api/v1/files/upload?path=limited", body, contentType, true)
	if resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("at-limit upload status = %d, want 201: %s", resp.StatusCode, respBody)
	}
	uploaded, err := os.ReadFile(filepath.Join(env.workspace, "limited", "at-limit.bin"))
	if err != nil {
		t.Fatalf("at-limit file missing: %v", err)
	}
	if len(uploaded) != limit {
		t.Fatalf("at-limit file size = %d, want %d", len(uploaded), limit)
	}

	// Over the limit by a small margin so the server can drain the rest of
	// the connection after responding early.
	over := strings.Repeat("b", limit+64<<10)
	body, contentType = multipartUpload(t, "over.bin", over)
	resp = env.request(t, http.MethodPost, "/api/v1/files/upload?path=limited", body, contentType, true)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("over-limit upload status = %d, want 413: %s", resp.StatusCode, respBody)
	}
	respBody, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(respBody), "max upload size") || !strings.Contains(string(respBody), fmt.Sprintf("%d", limit)) {
		t.Errorf("over-limit error = %q, want it to mention max upload size and %d", respBody, limit)
	}
	if _, err := os.Stat(filepath.Join(env.workspace, "limited", "over.bin")); !os.IsNotExist(err) {
		t.Fatalf("over-limit partial file left on disk: err = %v", err)
	}
}

// TestFileUploadAbortedRemovesPartialFile checks that a client abort in the
// middle of a part does not leave a truncated destination file behind.
func TestFileUploadAbortedRemovesPartialFile(t *testing.T) {
	env := newTestEnv(t, 1, false)
	pr, pw := io.Pipe()
	writer := multipart.NewWriter(pw)
	go func() {
		part, err := writer.CreateFormFile("file", "partial.bin")
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_, _ = part.Write(bytes.Repeat([]byte("x"), 32<<10))
		// Abort instead of finishing the multipart body.
		_ = pw.CloseWithError(fmt.Errorf("client aborted"))
	}()

	req, err := http.NewRequest(http.MethodPost, env.server.URL+"/api/v1/files/upload?path=abort", pr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+webuiTestKey)
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("aborted upload request succeeded, want a client error")
	}

	// mkdirAllDir runs before the body is read, so the destination
	// directory appearing proves the handler reached the upload.
	dir := filepath.Join(env.workspace, "abort")
	partial := filepath.Join(dir, "partial.bin")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("upload destination directory was never created")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for {
		if _, statErr := os.Stat(partial); os.IsNotExist(statErr) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("partial file left behind after aborted upload")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestFilesMkdirUploadRenameDelete(t *testing.T) {
	env := newTestEnv(t, 1, false)

	resp := env.requestJSON(t, http.MethodPost, "/api/v1/files/mkdir", map[string]string{"path": "uploads"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("mkdir status = %d, want 201", resp.StatusCode)
	}
	if info, err := os.Stat(filepath.Join(env.workspace, "uploads")); err != nil || !info.IsDir() {
		t.Fatalf("uploads directory missing: %v", err)
	}
	if resp := env.requestJSON(t, http.MethodPost, "/api/v1/files/mkdir", map[string]string{"path": "uploads"}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate mkdir status = %d, want 409", resp.StatusCode)
	}

	// A traversal-looking client filename is sanitized to a basename inside
	// the destination; nothing is written outside the workspace.
	body, contentType := multipartUpload(t, "../../escape.txt", "uploaded payload")
	resp = env.request(t, http.MethodPost, "/api/v1/files/upload?path=uploads", body, contentType, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload status = %d, want 201", resp.StatusCode)
	}
	uploaded, err := os.ReadFile(filepath.Join(env.workspace, "uploads", "escape.txt"))
	if err != nil {
		t.Fatalf("sanitized upload missing: %v", err)
	}
	if string(uploaded) != "uploaded payload" {
		t.Fatalf("uploaded content = %q", uploaded)
	}
	if _, err := os.Stat(filepath.Join(env.workspace, "..", "escape.txt")); err == nil {
		t.Fatal("upload escaped the workspace")
	}

	resp = env.requestJSON(t, http.MethodPost, "/api/v1/files/rename", map[string]string{
		"from": "uploads/escape.txt",
		"to":   "uploads/renamed.txt",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename status = %d, want 200", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(env.workspace, "uploads", "renamed.txt")); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}

	// Renaming onto an existing path conflicts.
	writeWorkspaceFile(t, filepath.Join(env.workspace, "other.txt"), "x")
	if resp := env.requestJSON(t, http.MethodPost, "/api/v1/files/rename", map[string]string{
		"from": "uploads/renamed.txt",
		"to":   "other.txt",
	}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("rename onto existing status = %d, want 409", resp.StatusCode)
	}

	// Non-recursive directory delete conflicts; recursive delete succeeds.
	if resp := env.request(t, http.MethodDelete, "/api/v1/files?path=uploads", nil, "", true); resp.StatusCode != http.StatusConflict {
		t.Fatalf("non-recursive delete status = %d, want 409", resp.StatusCode)
	}
	if resp := env.request(t, http.MethodDelete, "/api/v1/files?path=uploads&recursive=true", nil, "", true); resp.StatusCode != http.StatusOK {
		t.Fatalf("recursive delete status = %d, want 200", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(env.workspace, "uploads")); !os.IsNotExist(err) {
		t.Fatalf("uploads still exists after delete: %v", err)
	}
}

func TestFilesPathEscapeRejected(t *testing.T) {
	env := newTestEnv(t, 1, false)
	outsideName := "outside-" + filepath.Base(env.workspace) + ".txt"
	outside := filepath.Join(filepath.Dir(env.workspace), outsideName)
	writeWorkspaceFile(t, outside, "secret")
	t.Cleanup(func() { _ = os.Remove(outside) })

	requests := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/files?path=../" + outsideName, ""},
		{http.MethodGet, "/api/v1/files/content?path=../" + outsideName, ""},
		{http.MethodPut, "/api/v1/files/content?path=../" + outsideName, "x"},
		{http.MethodDelete, "/api/v1/files?path=../" + outsideName, ""},
	}
	for _, req := range requests {
		resp := env.request(t, req.method, req.path, strings.NewReader(req.body), "text/plain", true)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s %s status = %d, want 400", req.method, req.path, resp.StatusCode)
		}
	}

	// Upload destination outside the workspace is rejected too.
	body, contentType := multipartUpload(t, "inside.txt", "x")
	resp := env.request(t, http.MethodPost, "/api/v1/files/upload?path=..", body, contentType, true)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("upload escape status = %d, want 400", resp.StatusCode)
	}

	if resp := env.requestJSON(t, http.MethodPost, "/api/v1/files/mkdir", map[string]string{
		"path": "../escaped-dir",
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("mkdir escape status = %d, want 400", resp.StatusCode)
	}
	if resp := env.requestJSON(t, http.MethodPost, "/api/v1/files/rename", map[string]string{
		"from": "../" + outsideName,
		"to":   "inside.txt",
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("rename escape status = %d, want 400", resp.StatusCode)
	}
}

// Issue 5: a symlink to a directory must list as is_dir:true (with
// is_symlink:true); a broken symlink lists as is_dir:false without error.
func TestFileListSymlinkDirReportsIsDir(t *testing.T) {
	env := newTestEnv(t, 1, false)
	realDir := filepath.Join(env.workspace, "realdir")
	writeWorkspaceFile(t, filepath.Join(realDir, "inside.txt"), "inside\n")
	if err := os.Symlink(realDir, filepath.Join(env.workspace, "linkdir")); err != nil {
		t.Skipf("cannot create symlinks on this host: %v", err)
	}
	if err := os.Symlink(filepath.Join(env.workspace, "missing-target"), filepath.Join(env.workspace, "broken-link")); err != nil {
		t.Skipf("cannot create symlinks on this host: %v", err)
	}

	resp := env.request(t, http.MethodGet, "/api/v1/files?path=", nil, "", true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("list status = %d, want 200: %s", resp.StatusCode, body)
	}
	listing := decodeResponse[struct {
		Path    string      `json:"path"`
		Entries []fileEntry `json:"entries"`
	}](t, resp)

	byName := make(map[string]fileEntry, len(listing.Entries))
	for _, e := range listing.Entries {
		byName[e.Name] = e
	}
	linkDir, ok := byName["linkdir"]
	if !ok {
		t.Fatalf("listing missing linkdir: %+v", listing.Entries)
	}
	if !linkDir.IsDir || !linkDir.IsSymlink {
		t.Errorf("linkdir = %+v, want is_dir:true is_symlink:true", linkDir)
	}
	broken, ok := byName["broken-link"]
	if !ok {
		t.Fatalf("listing missing broken-link: %+v", listing.Entries)
	}
	if broken.IsDir || !broken.IsSymlink {
		t.Errorf("broken-link = %+v, want is_dir:false is_symlink:true", broken)
	}
	if rd := byName["realdir"]; !rd.IsDir || rd.IsSymlink {
		t.Errorf("realdir = %+v, want is_dir:true is_symlink:false", rd)
	}
}

func TestFileCopyEndpoint(t *testing.T) {
	env := newTestEnv(t, 1, false)

	type copyMeta struct {
		Path        string    `json:"path"`
		Size        int64     `json:"size"`
		IsDir       bool      `json:"is_dir"`
		ModTime     time.Time `json:"mod_time"`
		Permissions string    `json:"permissions"`
	}
	copyTo := func(from, to, query string) *http.Response {
		t.Helper()
		return env.requestJSON(t, http.MethodPost, "/api/v1/files/copy"+query, map[string]string{"from": from, "to": to})
	}

	// File copy into not-yet-existing nested parents: 201 + metadata,
	// content matches on disk and through the read API.
	writeWorkspaceFile(t, filepath.Join(env.workspace, "hello.txt"), "hello world\n")
	resp := copyTo("hello.txt", "nested/deep/copy.txt", "")
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("copy file status = %d, want 201: %s", resp.StatusCode, body)
	}
	meta := decodeResponse[copyMeta](t, resp)
	if meta.Size != int64(len("hello world\n")) || meta.IsDir || meta.Permissions == "" || meta.ModTime.IsZero() {
		t.Fatalf("copy metadata = %+v, want file size/mode/mod_time set", meta)
	}
	if data, err := os.ReadFile(filepath.Join(env.workspace, "nested", "deep", "copy.txt")); err != nil || string(data) != "hello world\n" {
		t.Fatalf("copied file = %q, %v", data, err)
	}
	get := env.request(t, http.MethodGet, "/api/v1/files/content?path=nested/deep/copy.txt", nil, "", true)
	if get.StatusCode != http.StatusOK {
		t.Fatalf("GET copied file status = %d, want 200", get.StatusCode)
	}
	if content := decodeResponse[fileContentResponse](t, get); content.Content != "hello world\n" {
		t.Fatalf("round-tripped copied content = %q", content.Content)
	}

	// Destination exists without overwrite: 409, destination untouched.
	if resp := copyTo("hello.txt", "nested/deep/copy.txt", ""); resp.StatusCode != http.StatusConflict {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("copy onto existing status = %d, want 409: %s", resp.StatusCode, body)
	}
	// With overwrite=true the destination is replaced by the source.
	writeWorkspaceFile(t, filepath.Join(env.workspace, "nested", "deep", "copy.txt"), "stale\n")
	if resp := copyTo("hello.txt", "nested/deep/copy.txt", "?overwrite=true"); resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("overwrite copy status = %d, want 201: %s", resp.StatusCode, body)
	}
	if data, err := os.ReadFile(filepath.Join(env.workspace, "nested", "deep", "copy.txt")); err != nil || string(data) != "hello world\n" {
		t.Fatalf("overwritten copy = %q, %v", data, err)
	}

	// Recursive directory copy preserves nested structure.
	writeWorkspaceFile(t, filepath.Join(env.workspace, "srcdir", "top.txt"), "top\n")
	writeWorkspaceFile(t, filepath.Join(env.workspace, "srcdir", "sub", "inner.txt"), "inner\n")
	if resp := copyTo("srcdir", "dstdir", ""); resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("copy dir status = %d, want 201: %s", resp.StatusCode, body)
	}
	for rel, want := range map[string]string{"top.txt": "top\n", filepath.Join("sub", "inner.txt"): "inner\n"} {
		if data, err := os.ReadFile(filepath.Join(env.workspace, "dstdir", rel)); err != nil || string(data) != want {
			t.Fatalf("copied dir file %s = %q, %v", rel, data, err)
		}
	}

	// Symlinks inside a copied tree are recreated as symlinks (skipped
	// where this host cannot create symlinks at all).
	linkTarget := filepath.Join(env.workspace, "srcdir", "top.txt")
	if err := os.Symlink(linkTarget, filepath.Join(env.workspace, "srcdir", "link.txt")); err == nil {
		if resp := copyTo("srcdir", "linkdst", ""); resp.StatusCode != http.StatusCreated {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("copy dir with symlink status = %d, want 201: %s", resp.StatusCode, body)
		}
		info, err := os.Lstat(filepath.Join(env.workspace, "linkdst", "link.txt"))
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("copied symlink info = %v, %v, want a symlink", info, err)
		}
		if target, err := os.Readlink(filepath.Join(env.workspace, "linkdst", "link.txt")); err != nil || target != linkTarget {
			t.Fatalf("copied symlink target = %q, %v, want %q", target, err, linkTarget)
		}
	} else {
		t.Logf("skipping symlink-in-tree assertions: %v", err)
	}

	// Copying a directory into itself/descendant: 400.
	if resp := copyTo("srcdir", "srcdir/inner/copy", ""); resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("copy dir into itself status = %d, want 400: %s", resp.StatusCode, body)
	}

	// Same source and destination: 400.
	if resp := copyTo("hello.txt", "hello.txt", ""); resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("copy onto itself status = %d, want 400: %s", resp.StatusCode, body)
	}

	// Missing source: 404, and no destination left behind.
	if resp := copyTo("missing.txt", "should-not-exist.txt", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("copy missing source status = %d, want 404", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(env.workspace, "should-not-exist.txt")); !os.IsNotExist(err) {
		t.Fatalf("destination of failed copy exists: %v", err)
	}

	// Destination parent that is an existing file: 400, nothing created.
	writeWorkspaceFile(t, filepath.Join(env.workspace, "blocker"), "keep\n")
	if resp := copyTo("hello.txt", "blocker/sub/copy.txt", ""); resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("copy through file parent status = %d, want 400: %s", resp.StatusCode, body)
	}
	if data, err := os.ReadFile(filepath.Join(env.workspace, "blocker")); err != nil || string(data) != "keep\n" {
		t.Fatalf("blocker changed: %q, %v", data, err)
	}

	// PathGuard: source and destination escapes are both rejected when
	// external paths are disallowed.
	outsideName := "outside-copy-" + filepath.Base(env.workspace) + ".txt"
	outside := filepath.Join(filepath.Dir(env.workspace), outsideName)
	writeWorkspaceFile(t, outside, "secret")
	t.Cleanup(func() { _ = os.Remove(outside) })
	if resp := copyTo("../"+outsideName, "stolen.txt", ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("copy source escape status = %d, want 400", resp.StatusCode)
	}
	if resp := copyTo("hello.txt", "../"+outsideName, ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("copy destination escape status = %d, want 400", resp.StatusCode)
	}
}

func TestFilesNotFoundAndAuth(t *testing.T) {
	env := newTestEnv(t, 1, false)

	if resp := env.request(t, http.MethodGet, "/api/v1/files/content?path=missing.txt", nil, "", true); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing content status = %d, want 404", resp.StatusCode)
	}
	if resp := env.request(t, http.MethodDelete, "/api/v1/files?path=missing.txt", nil, "", true); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing delete status = %d, want 404", resp.StatusCode)
	}
	if resp := env.request(t, http.MethodDelete, "/api/v1/files?path=.&recursive=true", nil, "", true); resp.StatusCode != http.StatusConflict {
		t.Fatalf("workspace root delete status = %d, want 409", resp.StatusCode)
	}

	unauthenticated := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/files"},
		{http.MethodGet, "/api/v1/files/content?path=x"},
		{http.MethodPut, "/api/v1/files/content?path=x"},
		{http.MethodPost, "/api/v1/files/mkdir"},
		{http.MethodPost, "/api/v1/files/upload"},
		{http.MethodPost, "/api/v1/files/rename"},
		{http.MethodPost, "/api/v1/files/copy"},
		{http.MethodDelete, "/api/v1/files?path=x"},
	}
	for _, req := range unauthenticated {
		resp := env.request(t, req.method, req.path, nil, "", false)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s without auth status = %d, want 401", req.method, req.path, resp.StatusCode)
		}
	}
}
