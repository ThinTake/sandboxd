package activity

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ThinTake/sandboxd/internal/auth"
)

// fakeMCP records the request body it received and answers with a canned
// JSON-RPC response. initialize also sets a session header.
type fakeMCP struct {
	body    []byte
	status  int
	payload string
}

func (f *fakeMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		f.body = b
	}
	if strings.Contains(string(f.body), `"initialize"`) {
		w.Header().Set("Mcp-Session-Id", "sess-123")
	}
	w.Header().Set("Content-Type", "application/json")
	status := f.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, f.payload)
}

func postRequest(t *testing.T, body string, sessionID string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	return req
}

const toolCallBody = `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"shell","arguments":{"command":"echo hi","timeout":1000}}}`
const toolOKBody = `{"jsonrpc":"2.0","id":7,"result":{"content":[{"type":"text","text":"hi\n"}],"isError":false}}`

func TestMiddlewareRecordsStartedAndCompleted(t *testing.T) {
	store := NewStore()
	fake := &fakeMCP{payload: toolOKBody}
	handler := Middleware(store, fake)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, postRequest(t, toolCallBody, ""))

	if rec.Code != http.StatusOK || rec.Body.String() != toolOKBody {
		t.Fatalf("proxied response = %d %q", rec.Code, rec.Body.String())
	}
	if string(fake.body) != toolCallBody {
		t.Fatalf("handler body = %q, want byte-identical %q", fake.body, toolCallBody)
	}
	evs := store.List(0, 0)
	if len(evs) != 2 {
		t.Fatalf("events = %+v, want started+completed", evs)
	}
	started, done := evs[0], evs[1]
	if started.Kind != KindToolStarted || started.Status != StatusRunning || started.Tool != "shell" {
		t.Fatalf("started = %+v", started)
	}
	if !strings.Contains(started.ArgsSummary, "command=echo hi") || !strings.Contains(started.ArgsSummary, "timeout=1000") {
		t.Fatalf("args_summary = %q", started.ArgsSummary)
	}
	if done.Kind != KindToolCompleted || done.Status != StatusSucceeded || done.ResultSummary != "hi\n" || done.ID != started.ID {
		t.Fatalf("completed = %+v", done)
	}
}

func TestMiddlewareIsErrorAndHTTP500Fail(t *testing.T) {
	store := NewStore()
	isErrorBody := `{"jsonrpc":"2.0","id":7,"result":{"content":[{"type":"text","text":"boom happened"}],"isError":true}}`
	fake := &fakeMCP{payload: isErrorBody}
	rec := httptest.NewRecorder()
	Middleware(store, fake).ServeHTTP(rec, postRequest(t, toolCallBody, ""))
	evs := store.List(0, 0)
	if len(evs) != 2 || evs[1].Kind != KindToolFailed || evs[1].Status != StatusFailed {
		t.Fatalf("isError events = %+v, want failed completion", evs)
	}
	if !strings.Contains(evs[1].Error, "boom happened") {
		t.Fatalf("isError error text = %q", evs[1].Error)
	}

	store2 := NewStore()
	fake500 := &fakeMCP{status: http.StatusInternalServerError, payload: `{"jsonrpc":"2.0","id":7,"error":{"code":-32000,"message":"server exploded"}}`}
	rec2 := httptest.NewRecorder()
	Middleware(store2, fake500).ServeHTTP(rec2, postRequest(t, toolCallBody, ""))
	evs2 := store2.List(0, 0)
	if len(evs2) != 2 || evs2[1].Status != StatusFailed || !strings.Contains(evs2[1].Error, "500") {
		t.Fatalf("http500 events = %+v, want failed with 500 error", evs2)
	}
}

func TestMiddlewareTruncatesLongArguments(t *testing.T) {
	store := NewStore()
	long := strings.Repeat("y", 5000)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write","arguments":{"path":"big.txt","content":"` + long + `"}}}`
	fake := &fakeMCP{payload: toolOKBody}
	Middleware(store, fake).ServeHTTP(httptest.NewRecorder(), postRequest(t, body, ""))
	evs := store.List(0, 0)
	if len(evs) == 0 || strings.Contains(evs[0].ArgsSummary, long) {
		t.Fatalf("long content stored verbatim: %+v", evs)
	}
	if !strings.Contains(evs[0].ArgsSummary, "…(5000 chars)") {
		t.Fatalf("args_summary missing truncation suffix: %q", evs[0].ArgsSummary)
	}
	if string(fake.body) != body {
		t.Fatal("handler did not receive the full long body byte-identically")
	}
}

func TestMiddlewareInitializeMapsClient(t *testing.T) {
	store := NewStore()
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"my-client","version":"0.1.0"}}}`
	initResp := `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"sandboxd","version":"0.1.0"}}}`
	fake := &fakeMCP{payload: initResp}
	handler := Middleware(store, fake)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, postRequest(t, initBody, ""))
	if rec.Header().Get("Mcp-Session-Id") != "sess-123" {
		t.Fatalf("session header not proxied: %v", rec.Header())
	}
	evs := store.List(0, 0)
	if len(evs) != 1 || evs[0].Kind != KindClientConnected || evs[0].Tool != "" || evs[0].ArgsSummary != "my-client 0.1.0" {
		t.Fatalf("after initialize events = %+v", evs)
	}
	// A later call on that session resolves the client label.
	fake.payload = toolOKBody
	handler.ServeHTTP(httptest.NewRecorder(), postRequest(t, toolCallBody, "sess-123"))
	evs = store.List(0, 0)
	if len(evs) != 3 {
		t.Fatalf("events after call = %+v, want connected+started+completed", evs)
	}
	if evs[1].Client != "my-client 0.1.0" || evs[2].Client != "my-client 0.1.0" {
		t.Fatalf("call events missing client label: %+v", evs[1:])
	}
	// Unknown session -> empty client.
	handler.ServeHTTP(httptest.NewRecorder(), postRequest(t, toolCallBody, "nope"))
	evs = store.List(0, 0)
	if evs[len(evs)-2].Client != "" {
		t.Fatalf("unknown-session started client = %q, want empty", evs[len(evs)-2].Client)
	}
}

func TestMiddlewarePassThroughMethods(t *testing.T) {
	store := NewStore()
	fake := &fakeMCP{payload: `{"jsonrpc":"2.0","id":2,"result":{"tools":[]}`}
	handler := Middleware(store, fake)
	// tools/list POST: no events.
	handler.ServeHTTP(httptest.NewRecorder(), postRequest(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`, ""))
	// GET (SSE stream path): untouched, no events.
	getReq := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	handler.ServeHTTP(httptest.NewRecorder(), getReq)
	if store.Count() != 0 {
		t.Fatalf("non-tool-call requests recorded %d events", store.Count())
	}
}

func TestMiddlewareLargeBodyPassThrough(t *testing.T) {
	store := NewStore()
	big := strings.Repeat("z", (8<<20)+4096)
	body := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"write","arguments":{"path":"big.txt","content":"` + big + `"}}}`
	fake := &fakeMCP{payload: toolOKBody}
	rec := httptest.NewRecorder()
	Middleware(store, fake).ServeHTTP(rec, postRequest(t, body, ""))
	if !bytes.Equal(fake.body, []byte(body)) {
		t.Fatalf("large body not byte-identical: got %d bytes, want %d", len(fake.body), len(body))
	}
	evs := store.List(0, 0)
	if len(evs) != 2 {
		t.Fatalf("large-body events = %+v, want started+completed", evs)
	}
	if evs[0].Tool != "write" {
		t.Fatalf("large-body tool = %q, want best-effort extracted %q", evs[0].Tool, "write")
	}
	if evs[1].Status != StatusSucceeded {
		t.Fatalf("large-body completion = %+v", evs[1])
	}
}

func TestMiddlewareLargeBodyGenericToolFallback(t *testing.T) {
	// Name buried beyond the 8 MiB prefix: nothing extractable.
	store := NewStore()
	big := strings.Repeat("z", (8<<20)+10)
	body := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"arguments":{"content":"` + big + `"},"name":"write"}}`
	fake := &fakeMCP{payload: toolOKBody}
	Middleware(store, fake).ServeHTTP(httptest.NewRecorder(), postRequest(t, body, ""))
	if !bytes.Equal(fake.body, []byte(body)) {
		t.Fatal("large generic body not byte-identical")
	}
	evs := store.List(0, 0)
	if len(evs) != 2 || evs[0].Tool != "(large request)" {
		t.Fatalf("large generic events = %+v, want tool (large request)", evs)
	}
}

// TestMiddlewareInsideAuthRejectsWithoutEvent verifies the production
// wiring order — RequireAPIKeyWithQueryKey(auth, Middleware(store, handler),
// "api_key") — using the real authenticator: an unauthenticated request is
// rejected before the middleware runs, so it records no event and never
// reaches the MCP handler. (cmd/sandboxd tests verify the same guarantee
// against the actual router wiring.)
func TestMiddlewareInsideAuthRejectsWithoutEvent(t *testing.T) {
	authenticator, err := auth.NewBearerAuthenticator([]string{"secret-key"})
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore()
	fake := &fakeMCP{payload: toolOKBody}
	handler := auth.RequireAPIKeyWithQueryKey(authenticator, Middleware(store, fake), "api_key")

	// No credentials at all.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, postRequest(t, toolCallBody, ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
	if len(fake.body) != 0 || store.Count() != 0 {
		t.Fatalf("unauthenticated request reached MCP/recorded events: body=%q events=%d", fake.body, store.Count())
	}

	// Wrong query key likewise.
	req := postRequest(t, toolCallBody, "")
	req.URL.RawQuery = "api_key=wrong"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || store.Count() != 0 {
		t.Fatalf("wrong-key status = %d events = %d, want 401/0", rec.Code, store.Count())
	}

	// Correct query key passes auth and records exactly one call.
	req = postRequest(t, toolCallBody, "")
	req.URL.RawQuery = "api_key=secret-key"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || store.Count() != 2 {
		t.Fatalf("query-key status = %d events = %d, want 200/2", rec.Code, store.Count())
	}
}

func TestMiddlewareSSEFramedResponse(t *testing.T) {
	store := NewStore()
	sse := "event: message\ndata: " + toolOKBody + "\n\n"
	fake := &fakeMCP{payload: sse}
	rec := httptest.NewRecorder()
	Middleware(store, fake).ServeHTTP(rec, postRequest(t, toolCallBody, ""))
	if rec.Body.String() != sse {
		t.Fatalf("SSE body altered: %q", rec.Body.String())
	}
	evs := store.List(0, 0)
	if len(evs) != 2 || evs[1].Status != StatusSucceeded || evs[1].ResultSummary != "hi\n" {
		t.Fatalf("SSE events = %+v", evs)
	}
}
