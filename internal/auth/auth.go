// Package auth implements sandboxd authentication: Bearer API keys for
// programmatic clients and HMAC-signed session cookies for the web UI and
// WebSocket clients. The Authenticator interface keeps the door open for
// OAuth 2.1 later.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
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

	maxLoginBodyBytes = 1 << 20 // 1 MiB
	sessionPayloadV1  = "v1:"
)

// Authenticator decides whether an inbound HTTP request is authenticated.
type Authenticator interface {
	Authenticate(r *http.Request) error
}

// NoopAuthenticator allows every request. It backs auth.mode "none" (dev only).
type NoopAuthenticator struct{}

// Authenticate always succeeds.
func (NoopAuthenticator) Authenticate(*http.Request) error { return nil }

// BearerAuthenticator validates API keys supplied as "Authorization: Bearer
// <token>" and HMAC-signed session cookies minted by LoginHandler.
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

// WithSecureCookies controls the Secure attribute on session cookies. It
// defaults to false because the daemon usually runs behind a container-local
// HTTP listener; enable it when serving over TLS.
func WithSecureCookies(secure bool) Option {
	return func(a *BearerAuthenticator) { a.secureCookies = secure }
}

// WithClock overrides the clock used for session expiry (tests only).
func WithClock(now func() time.Time) Option {
	return func(a *BearerAuthenticator) {
		if now != nil {
			a.now = now
		}
	}
}

// NewBearerAuthenticator builds an authenticator from plaintext API keys.
func NewBearerAuthenticator(apiKeys []string, opts ...Option) (*BearerAuthenticator, error) {
	a := &BearerAuthenticator{
		cookieName: DefaultCookieName,
		sessionTTL: DefaultSessionTTL,
		now:        time.Now,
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

	// Hash ordering must not depend on configuration ordering so the derived
	// session signing key is stable across config reloads.
	sort.Slice(a.keyHashes, func(i, j int) bool {
		return string(a.keyHashes[i][:]) < string(a.keyHashes[j][:])
	})
	a.sessionKey = deriveSessionKey(a.keyHashes)
	return a, nil
}

// Authenticate accepts a valid Bearer token or a valid session cookie.
func (a *BearerAuthenticator) Authenticate(r *http.Request) error {
	if _, ok := a.authenticateMethod(r); !ok {
		return ErrUnauthorized
	}
	return nil
}

// LoginHandler handles POST /api/v1/auth/login. It accepts the key either as
// an Authorization: Bearer header or as {"api_key":"..."} in a JSON body, and
// answers with an HttpOnly, SameSite=Strict session cookie.
func (a *BearerAuthenticator) LoginHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"authenticated": false,
				"error":         "invalid API key",
			})
			return
		}

		now := a.now()
		http.SetCookie(w, a.sessionCookie(a.issueSession(now), a.sessionTTL))
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"expires_at":    now.Add(a.sessionTTL).UTC().Format(time.RFC3339),
		})
	})
}

// LogoutHandler handles POST /api/v1/auth/logout by expiring the session cookie.
func (a *BearerAuthenticator) LogoutHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, a.clearSessionCookie())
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
	if token, ok := bearerToken(r.Header.Get("Authorization")); ok && a.checkAPIKey(token) {
		return "bearer", true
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
	payload := sessionPayloadV1 + strconv.FormatInt(now.Add(a.sessionTTL).Unix(), 10)
	return payload + ":" + base64.RawURLEncoding.EncodeToString(a.sign(payload))
}

func (a *BearerAuthenticator) checkSession(value string) bool {
	separator := strings.LastIndexByte(value, ':')
	if separator <= 0 {
		return false
	}
	payload, encodedMAC := value[:separator], value[separator+1:]
	mac, err := base64.RawURLEncoding.DecodeString(encodedMAC)
	if err != nil || subtle.ConstantTimeCompare(mac, a.sign(payload)) != 1 {
		return false
	}
	if !strings.HasPrefix(payload, sessionPayloadV1) {
		return false
	}
	expiresAt, err := strconv.ParseInt(strings.TrimPrefix(payload, sessionPayloadV1), 10, 64)
	if err != nil {
		return false
	}
	return a.now().Unix() < expiresAt
}

func (a *BearerAuthenticator) sign(payload string) []byte {
	mac := hmac.New(sha256.New, a.sessionKey)
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func (a *BearerAuthenticator) sessionCookie(value string, ttl time.Duration) *http.Cookie {
	return &http.Cookie{
		Name:     a.cookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		Expires:  a.now().Add(ttl),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   a.secureCookies,
	}
}

func (a *BearerAuthenticator) clearSessionCookie() *http.Cookie {
	return &http.Cookie{
		Name:     a.cookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0).UTC(),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   a.secureCookies,
	}
}

// RequireAuth wraps next, answering 401 Unauthorized unless auth accepts the request.
func RequireAuth(auth Authenticator, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth == nil || auth.Authenticate(r) != nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sandboxd"`)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAuthWithQueryKey wraps next like RequireAuth, but when the request has
// no Authorization header it also accepts the API key from the URL query
// parameter paramName (for clients that cannot set headers). The key is copied
// onto a cloned request as "Authorization: Bearer <key>" so it goes through the
// same authenticator path; the caller's request is never mutated. A non-empty
// Authorization header always wins: an invalid header is never rescued by a
// valid query key. Empty query values count as absent.
func RequireAuthWithQueryKey(auth Authenticator, next http.Handler, paramName string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if paramName != "" && r.Header.Get("Authorization") == "" {
			if key := r.URL.Query().Get(paramName); key != "" {
				r = r.Clone(r.Context())
				r.Header.Set("Authorization", "Bearer "+key)
			}
		}
		RequireAuth(auth, next).ServeHTTP(w, r)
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

func deriveSessionKey(hashes [][sha256.Size]byte) []byte {
	mac := hmac.New(sha256.New, []byte("sandboxd-session-key/v1"))
	for i := range hashes {
		mac.Write(hashes[i][:])
	}
	return mac.Sum(nil)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
