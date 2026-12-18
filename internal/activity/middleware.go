package activity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Caps applied by the middleware. Bodies up to MaxParseBytes are read fully
// (and restored byte-identically) so the JSON-RPC payload can be parsed;
// larger POST bodies are only prefixed-read and streamed through chained
// back — never buffered whole. Responses are captured for at most
// MaxCaptureBytes for result/error extraction; the rest still passes
// through to the client untouched.
const (
	// MaxParseBytes is the request-body parse cap (8 MiB).
	MaxParseBytes = 8 << 20
	// MaxCaptureBytes is the response capture cap (256 KiB).
	MaxCaptureBytes = 256 << 10
	// maxValueSummaryRunes caps each rendered argument value / result text.
	maxValueSummaryRunes = 200
	// maxErrorRunes caps recorded error text.
	maxErrorRunes = 200
)

// Middleware wraps an MCP Streamable HTTP handler and records activity
// events in store: tool.started before a tools/call is handled and
// tool.completed/tool.failed after, plus client.connected after a
// successful initialize. It must be mounted INSIDE the auth wrapper
// (RequireAPIKeyWithQueryKey(auth, Middleware(store, mcpHandler), "api_key"))
// so unauthenticated requests never reach it and never create events.
//
// Only POST requests are inspected; every other method (including the GET
// SSE stream) passes through untouched. The proxied request/response bytes
// are never altered: request bodies at/below the cap are restored from the
// parsed copy, larger ones are chained prefix+stream, and responses are
// written straight to the client while a bounded copy is captured for
// parsing. Any parse failure degrades to recording the HTTP status only.
func Middleware(store *Store, next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if store == nil || r.Method != http.MethodPost || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		handlePost(store, next, w, r)
	})
}

func handlePost(store *Store, next http.Handler, w http.ResponseWriter, r *http.Request) {
	// Read at most cap+1 bytes: enough to know whether the body fits the
	// parse cap without ever buffering an unbounded body.
	prefix, err := io.ReadAll(io.LimitReader(r.Body, MaxParseBytes+1))
	if err != nil || len(prefix) > MaxParseBytes {
		handleLargePost(store, next, w, r, prefix)
		return
	}

	// At/below the cap: restore the body byte-identically for the next
	// handler (fresh reader per GetBody call, exact ContentLength).
	body := prefix
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	r.ContentLength = int64(len(body))

	var envelope struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		next.ServeHTTP(w, r)
		return
	}

	switch envelope.Method {
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		_ = json.Unmarshal(envelope.Params, &params)
		tool := params.Name
		client := store.ClientForSession(r.Header.Get("Mcp-Session-Id"))
		id := store.RecordStart(tool, client, SummarizeArguments(params.Arguments))
		start := time.Now()
		capture := &captureWriter{ResponseWriter: w}
		next.ServeHTTP(capture, r)
		status, errText, resultSummary := classifyResponse(capture)
		store.RecordComplete(id, status, time.Since(start), errText, resultSummary)
	case "initialize":
		label := clientLabel(envelope.Params)
		capture := &captureWriter{ResponseWriter: w}
		next.ServeHTTP(capture, r)
		if capture.statusCode() < 400 {
			if sessionID := capture.Header().Get("Mcp-Session-Id"); sessionID != "" && label != "" {
				store.BindClient(sessionID, label)
			}
			store.RecordClientConnected(label)
		}
	default:
		// tools/list, ping, notifications, …: no events.
		next.ServeHTTP(w, r)
	}
}

// handleLargePost deals with a POST body larger than the parse cap (or one
// that errored mid-read). The prefix already read is chained back in front
// of the remaining stream so the next handler still receives the exact
// original bytes, and at most cap+1 bytes were ever held in memory. A
// best-effort tool name is extracted from the prefix; when the method is
// recognisably not tools/call nothing is recorded, when nothing can be
// extracted a generic "(large request)" tool call is recorded.
func handleLargePost(store *Store, next http.Handler, w http.ResponseWriter, r *http.Request, prefix []byte) {
	restore := func() {
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(prefix), r.Body))
		// The full body can no longer be replayed from memory.
		r.GetBody = nil
		// ContentLength is left as-is: prefix + remaining stream is still
		// exactly the original body.
	}
	method, tool := bestEffortLargeCall(prefix)
	if method != "" && method != "tools/call" {
		restore()
		next.ServeHTTP(w, r)
		return
	}
	if tool == "" {
		tool = "(large request)"
	}
	client := store.ClientForSession(r.Header.Get("Mcp-Session-Id"))
	id := store.RecordStart(tool, client, "")
	start := time.Now()
	restore()
	capture := &captureWriter{ResponseWriter: w}
	next.ServeHTTP(capture, r)
	status, errText, resultSummary := classifyResponse(capture)
	store.RecordComplete(id, status, time.Since(start), errText, resultSummary)
}

var (
	largeMethodRe = regexp.MustCompile(`"method"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	largeNameRe   = regexp.MustCompile(`"name"\s*:\s*"((?:[^"\\]|\\.)*)"`)
)

// bestEffortLargeCall extracts the JSON-RPC method and tool name from a
// capped body prefix: first a strict parse (a prefix that happens to end on
// a valid boundary), then a regex scan of the raw prefix.
func bestEffortLargeCall(prefix []byte) (method, tool string) {
	var envelope struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if err := json.Unmarshal(prefix, &envelope); err == nil && envelope.Method != "" {
		return envelope.Method, envelope.Params.Name
	}
	if m := largeMethodRe.FindSubmatch(prefix); m != nil {
		method = unquoteJSONish(string(m[1]))
	}
	if m := largeNameRe.FindSubmatch(prefix); m != nil {
		tool = unquoteJSONish(string(m[1]))
	}
	// A regex "name" is only meaningful for tools/call params.
	if method != "tools/call" {
		tool = ""
	}
	return method, tool
}

func unquoteJSONish(s string) string {
	if unq, err := strconv.Unquote(`"` + s + `"`); err == nil {
		return unq
	}
	return s
}

// clientLabel renders params.clientInfo as "name version" (either part may
// be empty).
func clientLabel(params json.RawMessage) string {
	var p struct {
		ClientInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return ""
	}
	return strings.TrimSpace(p.ClientInfo.Name + " " + p.ClientInfo.Version)
}

// rpcResponse is the slice of a JSON-RPC response the middleware reads.
type rpcResponse struct {
	Result *json.RawMessage `json:"result"`
	Error  *struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
	} `json:"error"`
}

// classifyResponse derives the recorded status, error text, and result
// summary from a captured response. HTTP >= 400, a JSON-RPC error, or
// result.isError mean "failed"; anything else (including an unparseable
// body) falls back to the HTTP status alone and never affects the proxied
// response.
func classifyResponse(capture *captureWriter) (status, errText, resultSummary string) {
	httpStatus := capture.statusCode()
	payload := lastJSONPayload(capture.buf.Bytes())
	var resp rpcResponse
	parsed := payload != nil && json.Unmarshal(payload, &resp) == nil

	if parsed && resp.Result != nil {
		resultSummary = resultSummaryOf(*resp.Result)
	}
	if httpStatus >= 400 {
		errText = fmt.Sprintf("http %d", httpStatus)
		if parsed && resp.Error != nil && resp.Error.Message != "" {
			errText += ": " + truncateRunes(resp.Error.Message, maxErrorRunes)
		}
		return StatusFailed, truncateRunes(errText, maxErrorRunes), resultSummary
	}
	if parsed && resp.Error != nil {
		msg := resp.Error.Message
		if msg == "" {
			msg = "JSON-RPC error"
		}
		return StatusFailed, truncateRunes(msg, maxErrorRunes), resultSummary
	}
	if parsed && resp.Result != nil && resultIsError(*resp.Result) {
		msg := resultSummary
		if msg == "" {
			msg = "tool reported error"
		}
		return StatusFailed, truncateRunes(msg, maxErrorRunes), resultSummary
	}
	return StatusSucceeded, "", resultSummary
}

// resultSummaryOf extracts the first text content of a tools/call result,
// truncated to ~200 runes.
func resultSummaryOf(result json.RawMessage) string {
	var r struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return ""
	}
	for _, c := range r.Content {
		if c.Text != "" {
			return truncateRunes(c.Text, maxValueSummaryRunes)
		}
	}
	return ""
}

func resultIsError(result json.RawMessage) bool {
	var r struct {
		IsError bool `json:"isError"`
	}
	return json.Unmarshal(result, &r) == nil && r.IsError
}

// lastJSONPayload returns the last JSON object payload in a captured
// response body: the body itself when it is plain JSON, otherwise the last
// SSE `data:` line payload. It returns nil when nothing parses.
func lastJSONPayload(body []byte) []byte {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil
	}
	if json.Valid(trimmed) {
		return trimmed
	}
	var last []byte
	for _, line := range strings.Split(string(body), "\n") {
		data, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data != "" && json.Valid([]byte(data)) {
			last = []byte(data)
		}
	}
	return last
}

// captureWriter forwards everything to the underlying writer unchanged
// while copying at most MaxCaptureBytes of the body for later parsing. It
// preserves Flusher behaviour (and http.ResponseController traversal via
// Unwrap) so streaming/SSE responses keep working.
type captureWriter struct {
	http.ResponseWriter
	buf    bytes.Buffer
	status int
	wrote  bool
}

func (w *captureWriter) statusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *captureWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *captureWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.buf.Len() < MaxCaptureBytes {
		room := MaxCaptureBytes - w.buf.Len()
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return w.ResponseWriter.Write(p)
}

// Flush implements http.Flusher so streaming handlers retain their ability
// to flush through the wrapper.
func (w *captureWriter) Flush() {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *captureWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
