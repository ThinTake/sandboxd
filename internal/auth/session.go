package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultCookieName is the session cookie name shared with the web UI.
	DefaultCookieName = "sandboxd_session"
	// DefaultSessionTTL is how long a login session remains valid.
	DefaultSessionTTL = 12 * time.Hour
	// DefaultRateLimitFailures is the failed-auth budget per IP per window.
	DefaultRateLimitFailures = 20
	// DefaultRateLimitWindow is the sliding window for failed-auth throttling.
	DefaultRateLimitWindow = time.Minute

	maxActiveSessions = 4096
	sessionPayloadV1  = "v1:"
)

type sessionMeta struct {
	Subject string
	OIDCSID string
	IDToken string
}

type sessionEntry struct {
	expiresAt int64
	subject   string
	oidcSid   string
	idToken   string
}

// sessionManager owns the HMAC-signed, revocable session cookies shared by the
// bearer and OIDC authenticators.
type sessionManager struct {
	key           []byte
	cookieName    string
	ttl           time.Duration
	secureCookies bool
	now           func() time.Time

	mu      sync.Mutex
	entries map[string]sessionEntry // sid -> session metadata + unix expiry
}

func newSessionManager(cookieName string, ttl time.Duration, secureCookies bool, now func() time.Time) (*sessionManager, error) {
	if cookieName == "" {
		cookieName = DefaultCookieName
	}
	if now == nil {
		now = time.Now
	}
	// Generate an ephemeral per-instance HMAC key so captured session cookies
	// cannot be used for offline brute-force against weak API keys.
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("auth: generate session signing key: %w", err)
	}
	return &sessionManager{
		key:           key,
		cookieName:    cookieName,
		ttl:           ttl,
		secureCookies: secureCookies,
		now:           now,
		entries:       make(map[string]sessionEntry),
	}, nil
}

func (m *sessionManager) issue(now time.Time, meta sessionMeta) string {
	var rawSID [16]byte
	_, _ = rand.Read(rawSID[:])
	sid := hex.EncodeToString(rawSID[:])
	expiresAt := now.Add(m.ttl).Unix()

	m.mu.Lock()
	m.pruneLocked(now.Unix())
	if len(m.entries) >= maxActiveSessions {
		// Evict the session closest to expiry.
		var oldestID string
		var oldestExp int64
		first := true
		for id, entry := range m.entries {
			if first || entry.expiresAt < oldestExp {
				oldestID = id
				oldestExp = entry.expiresAt
				first = false
			}
		}
		if oldestID != "" {
			delete(m.entries, oldestID)
		}
	}
	m.entries[sid] = sessionEntry{
		expiresAt: expiresAt,
		subject:   meta.Subject,
		oidcSid:   meta.OIDCSID,
		idToken:   meta.IDToken,
	}
	m.mu.Unlock()

	payload := sessionPayloadV1 + sid + ":" + strconv.FormatInt(expiresAt, 10)
	return payload + ":" + base64.RawURLEncoding.EncodeToString(m.sign(payload))
}

func (m *sessionManager) parseSession(value string) (sid string, expiresAt int64, ok bool) {
	separator := strings.LastIndexByte(value, ':')
	if separator <= 0 {
		return "", 0, false
	}
	payload, encodedMAC := value[:separator], value[separator+1:]
	mac, err := base64.RawURLEncoding.DecodeString(encodedMAC)
	if err != nil || subtle.ConstantTimeCompare(mac, m.sign(payload)) != 1 {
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
	if m.now().Unix() >= expiresAt {
		return "", 0, false
	}
	return sid, expiresAt, true
}

func (m *sessionManager) lookupSession(value string) (string, sessionEntry, bool) {
	sid, _, ok := m.parseSession(value)
	if !ok {
		return "", sessionEntry{}, false
	}
	nowUnix := m.now().Unix()
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, exists := m.entries[sid]
	if !exists || nowUnix >= entry.expiresAt {
		delete(m.entries, sid)
		return "", sessionEntry{}, false
	}
	return sid, entry, true
}

func (m *sessionManager) checkSession(value string) bool {
	_, _, ok := m.lookupSession(value)
	return ok
}

// revokeSession removes the session named by value and returns its metadata
// when it was present.
func (m *sessionManager) revokeSession(value string) (sessionEntry, bool) {
	sid, _, ok := m.parseSession(value)
	if !ok {
		return sessionEntry{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, exists := m.entries[sid]
	if exists {
		delete(m.entries, sid)
	}
	return entry, exists
}

// revokeByOIDC removes sessions matching a back-channel logout token. When
// oidcSid is present only that OP session is removed (optionally constrained
// by subject); otherwise every session for subject is removed.
func (m *sessionManager) revokeByOIDC(oidcSid, subject string) {
	if oidcSid == "" && subject == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for sid, entry := range m.entries {
		if oidcSid != "" {
			if entry.oidcSid == oidcSid && (subject == "" || entry.subject == subject) {
				delete(m.entries, sid)
			}
			continue
		}
		if entry.subject == subject {
			delete(m.entries, sid)
		}
	}
}

func (m *sessionManager) pruneLocked(nowUnix int64) {
	for id, entry := range m.entries {
		if nowUnix >= entry.expiresAt {
			delete(m.entries, id)
		}
	}
}

func (m *sessionManager) sign(payload string) []byte {
	mac := hmac.New(sha256.New, m.key)
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func (m *sessionManager) cookieIsSecure(r *http.Request) bool {
	return m.secureCookies || requestIsHTTPS(r)
}

func (m *sessionManager) sessionCookie(r *http.Request, value string) *http.Cookie {
	return &http.Cookie{
		Name:     m.cookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   int(m.ttl.Seconds()),
		Expires:  m.now().Add(m.ttl),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   m.cookieIsSecure(r),
	}
}

func (m *sessionManager) clearSessionCookie(r *http.Request) *http.Cookie {
	return &http.Cookie{
		Name:     m.cookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0).UTC(),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   m.cookieIsSecure(r),
	}
}
