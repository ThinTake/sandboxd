// Package auth implements sandboxd authentication: Bearer API keys or OAuth
// 2.1 / OpenID Connect for the MCP endpoint, plus HMAC-signed, revocable
// session cookies for web UI and WebSocket clients.
package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrUnauthorized is returned by Authenticator implementations when a request
// carries no valid credentials.
var ErrUnauthorized = errors.New("unauthorized")

const (
	maxLoginBodyBytes = 1 << 20 // 1 MiB
	maxTrackedIPs     = 4096
)

// Authenticator decides whether an inbound HTTP request is authenticated.
type Authenticator interface {
	Authenticate(r *http.Request) error
}

// APIKeyAuthenticator is optionally implemented by Authenticators that can
// verify programmatic API keys without accepting browser session cookies.
type APIKeyAuthenticator interface {
	AuthenticateAPIKey(r *http.Request) error
}

// NoopAuthenticator allows every request. It backs auth.mode "none" (dev only).
type NoopAuthenticator struct{}

// Authenticate always succeeds.
func (NoopAuthenticator) Authenticate(*http.Request) error { return nil }

// AuthenticateAPIKey always succeeds.
func (NoopAuthenticator) AuthenticateAPIKey(*http.Request) error { return nil }

// BearerAuthenticator validates API keys supplied as "Authorization: Bearer
// <token>" and HMAC-signed, revocable session cookies minted by LoginHandler.
//
// API keys are compared in constant time against SHA-256 digests captured at
// construction; the plaintext keys are never retained.
type BearerAuthenticator struct {
	keyHashes     [][sha256.Size]byte
	cookieName    string
	sessionTTL    time.Duration
	secureCookies bool
	now           func() time.Time
	limiter       *failureLimiter
	sessions      *sessionManager
}

// Option customizes a BearerAuthenticator.
type Option func(*BearerAuthenticator)

// WithCookieName overrides the session cookie name.
func WithCookieName(name string) Option {
	return func(a *BearerAuthenticator) {
		if name != "" {
			a.cookieName = name
		}
	}
}

// WithSessionTTL overrides how long minted sessions remain valid. A negative
// TTL is accepted (useful in tests) and yields immediately expired cookies.
func WithSessionTTL(ttl time.Duration) Option {
	return func(a *BearerAuthenticator) {
		a.sessionTTL = ttl
	}
}

// WithSecureCookies controls whether the Secure attribute is forced on session
// cookies regardless of transport. When false (default), Secure is still set
// automatically for TLS requests and X-Forwarded-Proto: https.
func WithSecureCookies(secure bool) Option {
	return func(a *BearerAuthenticator) { a.secureCookies = secure }
}

// WithClock overrides the clock used for session expiry and rate limiting (tests only).
func WithClock(now func() time.Time) Option {
	return func(a *BearerAuthenticator) {
		if now != nil {
			a.now = now
		}
	}
}

// WithRateLimit overrides the failed-authentication rate limit per client IP.
// Non-positive maxFailures disables throttling.
func WithRateLimit(maxFailures int, window time.Duration) Option {
	return func(a *BearerAuthenticator) {
		a.limiter = newFailureLimiter(maxFailures, window)
	}
}

// NewBearerAuthenticator builds an authenticator from plaintext API keys.
func NewBearerAuthenticator(apiKeys []string, opts ...Option) (*BearerAuthenticator, error) {
	a := &BearerAuthenticator{
		cookieName: DefaultCookieName,
		sessionTTL: DefaultSessionTTL,
		now:        time.Now,
		limiter:    newFailureLimiter(DefaultRateLimitFailures, DefaultRateLimitWindow),
	}
	for _, opt := range opts {
		opt(a)
	}

	for _, key := range apiKeys {
		if key = strings.TrimSpace(key); key != "" {
			a.keyHashes = append(a.keyHashes, sha256.Sum256([]byte(key)))
		}
	}
	if len(a.keyHashes) == 0 {
		return nil, errors.New("auth: at least one non-empty API key is required")
	}

	sessions, err := newSessionManager(a.cookieName, a.sessionTTL, a.secureCookies, a.now)
	if err != nil {
		return nil, err
	}
	a.sessions = sessions
	return a, nil
}

// Authenticate accepts a valid Bearer token or a valid session cookie.
func (a *BearerAuthenticator) Authenticate(r *http.Request) error {
	if _, ok := a.authenticateMethod(r); !ok {
		return ErrUnauthorized
	}
	return nil
}

// AuthenticateAPIKey accepts only a valid Authorization: Bearer API key (never
// a browser session cookie).
func (a *BearerAuthenticator) AuthenticateAPIKey(r *http.Request) error {
	token, ok := bearerToken(r.Header.Get("Authorization"))
	if !ok || !a.checkAPIKey(token) {
		return ErrUnauthorized
	}
	return nil
}

// LoginHandler handles POST /api/v1/auth/login. It accepts the key either as
// an Authorization: Bearer header or as {"api_key":"..."} in a JSON body, and
// answers with an HttpOnly, SameSite=Strict session cookie.
func (a *BearerAuthenticator) LoginHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := a.now()
		ip := clientIP(r)

		key, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok && r.Body != nil {
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLoginBodyBytes))
			if err == nil {
				var payload struct {
					APIKey string `json:"api_key"`
				}
				if json.Unmarshal(body, &payload) == nil {
					key = strings.TrimSpace(payload.APIKey)
					ok = key != ""
				}
			}
		}
		if !ok || !a.checkAPIKey(key) {
			if limited, retryAfter := a.limiter.recordFailureOrLimit(ip, now); limited {
				writeRateLimited(w, retryAfter)
				return
			}
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"authenticated": false,
				"error":         "invalid API key",
			})
			return
		}

		a.limiter.reset(ip)
		http.SetCookie(w, a.sessions.sessionCookie(r, a.issueSession(now)))
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"expires_at":    now.Add(a.sessionTTL).UTC().Format(time.RFC3339),
		})
	})
}

// LogoutHandler handles POST /api/v1/auth/logout by revoking the active
// session server-side (if present) and expiring the session cookie.
func (a *BearerAuthenticator) LogoutHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie(a.cookieName); err == nil {
			a.sessions.revokeSession(cookie.Value)
		}
		http.SetCookie(w, a.sessions.clearSessionCookie(r))
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
	})
}

// StatusHandler handles GET /api/v1/auth/status. It reports whether the
// request currently carries valid credentials (Bearer header or cookie).
func (a *BearerAuthenticator) StatusHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, ok := a.authenticateMethod(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"authenticated": false})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"method":        method,
		})
	})
}

func (a *BearerAuthenticator) authenticateMethod(r *http.Request) (string, bool) {
	// A non-empty Authorization header always wins: an invalid header is never
	// rescued by a session cookie.
	if rawAuth := r.Header.Get("Authorization"); strings.TrimSpace(rawAuth) != "" {
		if token, ok := bearerToken(rawAuth); ok && a.checkAPIKey(token) {
			return "bearer", true
		}
		return "", false
	}
	if cookie, err := r.Cookie(a.cookieName); err == nil && a.sessions.checkSession(cookie.Value) {
		return "session", true
	}
	return "", false
}

// checkAPIKey hashes the candidate once and compares it against every
// configured digest using crypto/subtle, accumulating the result so it does not
// short-circuit on the first key.
func (a *BearerAuthenticator) checkAPIKey(token string) bool {
	sum := sha256.Sum256([]byte(token))
	match := 0
	for i := range a.keyHashes {
		match |= subtle.ConstantTimeCompare(sum[:], a.keyHashes[i][:])
	}
	return match == 1
}

func (a *BearerAuthenticator) issueSession(now time.Time) string {
	return a.sessions.issue(now, sessionMeta{})
}

// RequireAuth wraps next, answering 401 Unauthorized unless auth accepts the request.
func RequireAuth(auth Authenticator, next http.Handler) http.Handler {
	return requireAuthWith(auth, false, next, "")
}

// RequireAPIKey wraps next like RequireAuth, but rejects browser session
// cookies when auth implements APIKeyAuthenticator (used on /mcp).
func RequireAPIKey(auth Authenticator, next http.Handler) http.Handler {
	return requireAuthWith(auth, true, next, "")
}

// RequireAPIKeyWithQueryKey is RequireAPIKey with optional query-parameter fallback
// (for clients that cannot set an Authorization header). The key is copied onto
// a cloned request as "Authorization: Bearer <key>" so the caller's request is
// never mutated. A non-empty Authorization header always wins.
func RequireAPIKeyWithQueryKey(auth Authenticator, next http.Handler, paramName string) http.Handler {
	return requireAuthWith(auth, true, next, paramName)
}

type rateLimitedAuthenticator interface {
	recordAuthFailureOrLimit(r *http.Request) (limited bool, retryAfter time.Duration)
	resetAuthRateLimit(r *http.Request)
}

func (a *BearerAuthenticator) recordAuthFailureOrLimit(r *http.Request) (bool, time.Duration) {
	if a.limiter == nil {
		return false, 0
	}
	return a.limiter.recordFailureOrLimit(clientIP(r), a.now())
}

func (a *BearerAuthenticator) resetAuthRateLimit(r *http.Request) {
	if a.limiter == nil {
		return
	}
	a.limiter.reset(clientIP(r))
}

func requireAuthWith(auth Authenticator, apiKeyOnly bool, next http.Handler, paramName string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth == nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sandboxd"`)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}

		var err error
		if apiKeyOnly {
			candidate := r
			if paramName != "" && r.Header.Get("Authorization") == "" {
				if key := r.URL.Query().Get(paramName); key != "" {
					candidate = r.Clone(r.Context())
					candidate.Header.Set("Authorization", "Bearer "+key)
				}
			}
			if keyAuth, ok := auth.(APIKeyAuthenticator); ok {
				err = keyAuth.AuthenticateAPIKey(candidate)
			} else {
				err = auth.Authenticate(candidate)
			}
		} else {
			err = auth.Authenticate(r)
		}
		if err != nil {
			if rl, ok := auth.(rateLimitedAuthenticator); ok {
				if limited, retryAfter := rl.recordAuthFailureOrLimit(r); limited {
					writeRateLimited(w, retryAfter)
					return
				}
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="sandboxd"`)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		if apiKeyOnly {
			if rl, ok := auth.(rateLimitedAuthenticator); ok {
				rl.resetAuthRateLimit(r)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func bearerToken(header string) (string, bool) {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(strings.TrimSpace(scheme), "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}

func requestIsHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

func clientIP(r *http.Request) string {
	if r == nil || r.RemoteAddr == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func writeRateLimited(w http.ResponseWriter, retryAfter time.Duration) {
	secs := int(retryAfter.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeJSON(w, http.StatusTooManyRequests, map[string]any{
		"authenticated": false,
		"error":         "too many failed authentication attempts; try again later",
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

type failureLimiter struct {
	mu          sync.Mutex
	maxFailures int
	window      time.Duration
	entries     map[string][]time.Time
}

func newFailureLimiter(maxFailures int, window time.Duration) *failureLimiter {
	if maxFailures <= 0 || window <= 0 {
		return nil
	}
	return &failureLimiter{
		maxFailures: maxFailures,
		window:      window,
		entries:     make(map[string][]time.Time),
	}
}

// recordFailureOrLimit atomically checks whether ip has already reached the
// failure budget and, if not, records a new failure under the same lock.
func (l *failureLimiter) recordFailureOrLimit(ip string, now time.Time) (bool, time.Duration) {
	if l == nil {
		return false, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.entries[ip]; !exists && len(l.entries) >= maxTrackedIPs {
		l.evictStaleLocked(now)
	}
	active := l.pruneIPLocked(ip, now)
	if len(active) >= l.maxFailures {
		retry := active[0].Add(l.window).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return true, retry
	}
	l.entries[ip] = append(active, now)
	return false, 0
}

func (l *failureLimiter) reset(ip string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.entries, ip)
	l.mu.Unlock()
}

func (l *failureLimiter) pruneIPLocked(ip string, now time.Time) []time.Time {
	cutoff := now.Add(-l.window)
	times := l.entries[ip]
	keep := times[:0]
	for _, ts := range times {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	if len(keep) == 0 {
		delete(l.entries, ip)
		return nil
	}
	l.entries[ip] = keep
	return keep
}

func (l *failureLimiter) evictStaleLocked(now time.Time) {
	cutoff := now.Add(-l.window)
	for ip, times := range l.entries {
		hasRecent := false
		for _, ts := range times {
			if ts.After(cutoff) {
				hasRecent = true
				break
			}
		}
		if !hasRecent {
			delete(l.entries, ip)
		}
	}
	if len(l.entries) >= maxTrackedIPs {
		for ip := range l.entries {
			delete(l.entries, ip)
			break
		}
	}
}
