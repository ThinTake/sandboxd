// Package auth implements sandboxd authentication: Bearer API keys for
// programmatic clients and HMAC-signed, revocable session cookies for the web
// UI and WebSocket clients. The Authenticator interface keeps the door open for
// OAuth 2.1 later.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	// DefaultCookieName is the session cookie name shared with the web UI.
	DefaultCookieName = "sandboxd_session"
	// DefaultSessionTTL is how long a login session remains valid.
	DefaultSessionTTL = 12 * time.Hour
	// DefaultRateLimitFailures is the failed-auth budget per IP per window.
	DefaultRateLimitFailures = 20
	// DefaultRateLimitWindow is the sliding window for failed-auth throttling.
	DefaultRateLimitWindow = time.Minute

	maxLoginBodyBytes = 1 << 20 // 1 MiB
	maxActiveSessions = 4096
	maxTrackedIPs     = 4096
	sessionPayloadV1  = "v1:"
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
	sessionKey    []byte
	cookieName    string
	sessionTTL    time.Duration
	secureCookies bool
	now           func() time.Time
	limiter       *failureLimiter
	sessions      *sessionStore
}

type sessionStore struct {
	mu      sync.Mutex
	entries map[string]int64 // sid -> unix expiry
}

func newSessionStore() *sessionStore {
	return &sessionStore{entries: make(map[string]int64)}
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
		sessions:   newSessionStore(),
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

	// Generate an ephemeral per-instance HMAC key so captured session cookies
	// cannot be used for offline brute-force against weak API keys.
	sessionKey := make([]byte, 32)
	if _, err := rand.Read(sessionKey); err != nil {
		return nil, fmt.Errorf("auth: generate session signing key: %w", err)
	}
	a.sessionKey = sessionKey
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
		if allowed, retryAfter := a.limiter.allow(ip, now); !allowed {
			writeRateLimited(w, retryAfter)
			return
		}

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
			a.limiter.recordFailure(ip, now)
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"authenticated": false,
				"error":         "invalid API key",
			})
			return
		}

		a.limiter.reset(ip)
		http.SetCookie(w, a.sessionCookie(r, a.issueSession(now), a.sessionTTL))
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
			a.revokeSession(cookie.Value)
		}
		http.SetCookie(w, a.clearSessionCookie(r))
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
	if cookie, err := r.Cookie(a.cookieName); err == nil && a.checkSession(cookie.Value) {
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
	var rawSID [16]byte
	_, _ = rand.Read(rawSID[:])
	sid := hex.EncodeToString(rawSID[:])
	expiresAt := now.Add(a.sessionTTL).Unix()

	a.sessions.mu.Lock()
	a.pruneSessionsLocked(now.Unix())
	if len(a.sessions.entries) >= maxActiveSessions {
		// Evict the session closest to expiry.
		var oldestID string
		var oldestExp int64
		first := true
		for id, exp := range a.sessions.entries {
			if first || exp < oldestExp {
				oldestID = id
				oldestExp = exp
				first = false
			}
		}
		if oldestID != "" {
			delete(a.sessions.entries, oldestID)
		}
	}
	a.sessions.entries[sid] = expiresAt
	a.sessions.mu.Unlock()

	payload := sessionPayloadV1 + sid + ":" + strconv.FormatInt(expiresAt, 10)
	return payload + ":" + base64.RawURLEncoding.EncodeToString(a.sign(payload))
}

func (a *BearerAuthenticator) parseSession(value string) (sid string, expiresAt int64, ok bool) {
	separator := strings.LastIndexByte(value, ':')
	if separator <= 0 {
		return "", 0, false
	}
	payload, encodedMAC := value[:separator], value[separator+1:]
	mac, err := base64.RawURLEncoding.DecodeString(encodedMAC)
	if err != nil || subtle.ConstantTimeCompare(mac, a.sign(payload)) != 1 {
		return "", 0, false
	}
	if !strings.HasPrefix(payload, sessionPayloadV1) {
		return "", 0, false
	}
	rest := strings.TrimPrefix(payload, sessionPayloadV1)
	sid, expStr, found := strings.Cut(rest, ":")
	if !found || sid == "" {
		return "", 0, false
	}
	expiresAt, err = strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return "", 0, false
	}
	if a.now().Unix() >= expiresAt {
		return "", 0, false
	}
	return sid, expiresAt, true
}

func (a *BearerAuthenticator) checkSession(value string) bool {
	sid, _, ok := a.parseSession(value)
	if !ok {
		return false
	}
	nowUnix := a.now().Unix()
	a.sessions.mu.Lock()
	defer a.sessions.mu.Unlock()
	exp, exists := a.sessions.entries[sid]
	if !exists || nowUnix >= exp {
		delete(a.sessions.entries, sid)
		return false
	}
	return true
}

func (a *BearerAuthenticator) revokeSession(value string) {
	sid, _, ok := a.parseSession(value)
	if !ok {
		return
	}
	a.sessions.mu.Lock()
	delete(a.sessions.entries, sid)
	a.sessions.mu.Unlock()
}

func (a *BearerAuthenticator) pruneSessionsLocked(nowUnix int64) {
	for id, exp := range a.sessions.entries {
		if nowUnix >= exp {
			delete(a.sessions.entries, id)
		}
	}
}

func (a *BearerAuthenticator) sign(payload string) []byte {
	mac := hmac.New(sha256.New, a.sessionKey)
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func (a *BearerAuthenticator) cookieIsSecure(r *http.Request) bool {
	return a.secureCookies || requestIsHTTPS(r)
}

func (a *BearerAuthenticator) sessionCookie(r *http.Request, value string, ttl time.Duration) *http.Cookie {
	return &http.Cookie{
		Name:     a.cookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		Expires:  a.now().Add(ttl),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   a.cookieIsSecure(r),
	}
}

func (a *BearerAuthenticator) clearSessionCookie(r *http.Request) *http.Cookie {
	return &http.Cookie{
		Name:     a.cookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0).UTC(),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   a.cookieIsSecure(r),
	}
}

// RequireAuth wraps next, answering 401 Unauthorized unless auth accepts the request.
func RequireAuth(auth Authenticator, next http.Handler) http.Handler {
	return requireAuthWith(auth, false, next, "")
}

// RequireAuthWithQueryKey wraps next like RequireAuth, but when the request has
// no Authorization header it also accepts the API key from the URL query
// parameter paramName (for clients that cannot set headers). The key is copied
// onto a cloned request as "Authorization: Bearer <key>" so it goes through the
// same authenticator path; the caller's request is never mutated. A non-empty
// Authorization header always wins: an invalid header is never rescued by a
// valid query key. Empty query values count as absent.
func RequireAuthWithQueryKey(auth Authenticator, next http.Handler, paramName string) http.Handler {
	return requireAuthWith(auth, false, next, paramName)
}

// RequireAPIKey wraps next like RequireAuth, but rejects browser session
// cookies when auth implements APIKeyAuthenticator (used on /mcp).
func RequireAPIKey(auth Authenticator, next http.Handler) http.Handler {
	return requireAuthWith(auth, true, next, "")
}

// RequireAPIKeyWithQueryKey is RequireAPIKey with optional query-parameter fallback.
func RequireAPIKeyWithQueryKey(auth Authenticator, next http.Handler, paramName string) http.Handler {
	return requireAuthWith(auth, true, next, paramName)
}

type rateLimitedAuthenticator interface {
	checkRateLimit(r *http.Request) (allowed bool, retryAfter time.Duration)
	recordAuthFailure(r *http.Request)
}

func (a *BearerAuthenticator) checkRateLimit(r *http.Request) (bool, time.Duration) {
	if a.limiter == nil {
		return true, 0
	}
	return a.limiter.allow(clientIP(r), a.now())
}

func (a *BearerAuthenticator) recordAuthFailure(r *http.Request) {
	if a.limiter == nil {
		return
	}
	a.limiter.recordFailure(clientIP(r), a.now())
}

func requireAuthWith(auth Authenticator, apiKeyOnly bool, next http.Handler, paramName string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth == nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sandboxd"`)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		if rl, ok := auth.(rateLimitedAuthenticator); ok {
			if allowed, retryAfter := rl.checkRateLimit(r); !allowed {
				writeRateLimited(w, retryAfter)
				return
			}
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
			if err != nil && paramName != "" && r.Header.Get("Authorization") == "" {
				if key := r.URL.Query().Get(paramName); key != "" {
					candidate := r.Clone(r.Context())
					candidate.Header.Set("Authorization", "Bearer "+key)
					err = auth.Authenticate(candidate)
				}
			}
		}
		if err != nil {
			if rl, ok := auth.(rateLimitedAuthenticator); ok {
				rl.recordAuthFailure(r)
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="sandboxd"`)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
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

func (l *failureLimiter) allow(ip string, now time.Time) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	active := l.pruneIPLocked(ip, now)
	if len(active) < l.maxFailures {
		return true, 0
	}
	retry := active[0].Add(l.window).Sub(now)
	if retry < time.Second {
		retry = time.Second
	}
	return false, retry
}

func (l *failureLimiter) recordFailure(ip string, now time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.entries[ip]; !exists && len(l.entries) >= maxTrackedIPs {
		l.evictStaleLocked(now)
	}
	active := l.pruneIPLocked(ip, now)
	l.entries[ip] = append(active, now)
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
