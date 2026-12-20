package auth

import (
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	testKeyAlpha = "alpha-secret-key"
	testKeyBeta  = "beta-secret-key"
)

func newTestAuthenticator(t *testing.T, opts ...Option) *BearerAuthenticator {
	t.Helper()
	a, err := NewBearerAuthenticator([]string{testKeyAlpha, testKeyBeta}, opts...)
	if err != nil {
		t.Fatalf("NewBearerAuthenticator() error = %v", err)
	}
	return a
}

func TestNewBearerAuthenticatorRequiresKeys(t *testing.T) {
	tests := []struct {
		name string
		keys []string
	}{
		{name: "nil", keys: nil},
		{name: "empty", keys: []string{}},
		{name: "blank strings", keys: []string{"", "   "}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewBearerAuthenticator(tt.keys); err == nil {
				t.Fatal("NewBearerAuthenticator() error = nil, want error")
			}
		})
	}
}

func TestBearerAuthenticatorStoresOnlyHashedKeys(t *testing.T) {
	a := newTestAuthenticator(t)

	if len(a.keyHashes) != 2 {
		t.Fatalf("keyHashes length = %d, want 2", len(a.keyHashes))
	}
	alphaHash := sha256.Sum256([]byte(testKeyAlpha))
	betaHash := sha256.Sum256([]byte(testKeyBeta))
	var found int
	for _, hash := range a.keyHashes {
		if hash == alphaHash || hash == betaHash {
			found++
		}
	}
	if found != 2 {
		t.Errorf("keyHashes = %d known digests, want 2", found)
	}
	if dump := fmt.Sprintf("%+v", *a); strings.Contains(dump, testKeyAlpha) || strings.Contains(dump, testKeyBeta) {
		t.Errorf("authenticator retains plaintext keys: %s", dump)
	}
}

func TestBearerAuthenticatorConstantTimeKeyVerification(t *testing.T) {
	a := newTestAuthenticator(t)

	tests := []struct {
		name  string
		token string
		want  bool
	}{
		{name: "exact match", token: testKeyAlpha, want: true},
		{name: "second configured key", token: testKeyBeta, want: true},
		{name: "same-length near miss", token: testKeyAlpha[:len(testKeyAlpha)-1] + "X", want: false},
		{name: "prefix of valid key", token: testKeyAlpha[:len(testKeyAlpha)-1], want: false},
		{name: "valid key with suffix", token: testKeyAlpha + "X", want: false},
		{name: "uppercased key", token: strings.ToUpper(testKeyAlpha), want: false},
		{name: "empty token", token: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := a.checkAPIKey(tt.token); got != tt.want {
				t.Errorf("checkAPIKey(%q) = %v, want %v", tt.token, got, tt.want)
			}
		})
	}
}

func TestBearerAuthenticatorAuthenticate(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	a := newTestAuthenticator(t, WithClock(func() time.Time { return now }))
	session := a.issueSession(now)
	tampered := "v2" + session[2:]
	foreign, err := NewBearerAuthenticator([]string{"a-completely-different-key"}, WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	foreignSession := foreign.issueSession(now)

	tests := []struct {
		name      string
		authorize string
		cookie    *http.Cookie
		wantErr   bool
	}{
		{name: "no credentials", wantErr: true},
		{name: "wrong scheme", authorize: "Basic " + testKeyAlpha, wantErr: true},
		{name: "empty bearer", authorize: "Bearer ", wantErr: true},
		{name: "wrong key", authorize: "Bearer not-a-key", wantErr: true},
		{name: "scheme prefix only", authorize: "Bear " + testKeyAlpha, wantErr: true},
		{name: "valid first key", authorize: "Bearer " + testKeyAlpha},
		{name: "valid second key", authorize: "Bearer " + testKeyBeta},
		{name: "case insensitive scheme", authorize: "bEaReR " + testKeyAlpha},
		{name: "extra surrounding space", authorize: "Bearer   " + testKeyAlpha + "  "},
		{name: "valid session cookie", cookie: &http.Cookie{Name: DefaultCookieName, Value: session}},
		{name: "tampered session cookie", cookie: &http.Cookie{Name: DefaultCookieName, Value: tampered}, wantErr: true},
		{name: "session signed by another instance", cookie: &http.Cookie{Name: DefaultCookieName, Value: foreignSession}, wantErr: true},
		{name: "garbage session cookie", cookie: &http.Cookie{Name: DefaultCookieName, Value: "not-a-token"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/protected", nil)
			if tt.authorize != "" {
				req.Header.Set("Authorization", tt.authorize)
			}
			if tt.cookie != nil {
				req.AddCookie(tt.cookie)
			}

			err := a.Authenticate(req)
			if tt.wantErr {
				if !errors.Is(err, ErrUnauthorized) {
					t.Fatalf("Authenticate() error = %v, want ErrUnauthorized", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Authenticate() error = %v, want nil", err)
			}
		})
	}
}

func TestSessionCookieExpiry(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	expired := newTestAuthenticator(t,
		WithClock(func() time.Time { return now }),
		WithSessionTTL(-time.Minute),
	)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: expired.issueSession(now)})
	if err := expired.Authenticate(req); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expired session Authenticate() error = %v, want ErrUnauthorized", err)
	}

	clock := now
	future := newTestAuthenticator(t, WithClock(func() time.Time { return clock }))
	token := future.issueSession(now)
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: token})
	if err := future.Authenticate(req); err != nil {
		t.Fatalf("fresh session Authenticate() error = %v", err)
	}
	clock = now.Add(DefaultSessionTTL + time.Second)
	if err := future.Authenticate(req); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("elapsed session Authenticate() error = %v, want ErrUnauthorized", err)
	}
}

func TestLoginHandler(t *testing.T) {
	a := newTestAuthenticator(t)

	tests := []struct {
		name       string
		authorize  string
		body       string
		wantStatus int
		wantCookie bool
	}{
		{name: "bearer header", authorize: "Bearer " + testKeyAlpha, wantStatus: http.StatusOK, wantCookie: true},
		{name: "json api key", body: `{"api_key":"` + testKeyBeta + `"}`, wantStatus: http.StatusOK, wantCookie: true},
		{name: "invalid bearer", authorize: "Bearer nope", wantStatus: http.StatusUnauthorized},
		{name: "invalid json", body: `{"api_key":"nope"}`, wantStatus: http.StatusUnauthorized},
		{name: "missing credentials", wantStatus: http.StatusUnauthorized},
		{name: "malformed json", body: `{`, wantStatus: http.StatusUnauthorized},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(tt.body))
			if tt.authorize != "" {
				req.Header.Set("Authorization", tt.authorize)
			}
			rec := httptest.NewRecorder()
			a.LoginHandler().ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tt.wantStatus, rec.Body.String())
			}
			cookies := rec.Result().Cookies()
			if !tt.wantCookie {
				if len(cookies) != 0 {
					t.Fatalf("unexpected cookies: %v", cookies)
				}
				return
			}
			if len(cookies) != 1 {
				t.Fatalf("cookies = %v, want 1", cookies)
			}
			cookie := cookies[0]
			if cookie.Name != DefaultCookieName {
				t.Errorf("cookie name = %q, want %q", cookie.Name, DefaultCookieName)
			}
			if !cookie.HttpOnly {
				t.Error("session cookie must be HttpOnly")
			}
			if cookie.SameSite != http.SameSiteStrictMode {
				t.Errorf("SameSite = %v, want Strict", cookie.SameSite)
			}
			if cookie.Path != "/" {
				t.Errorf("Path = %q, want /", cookie.Path)
			}

			authed := httptest.NewRequest(http.MethodGet, "/", nil)
			authed.AddCookie(cookie)
			if err := a.Authenticate(authed); err != nil {
				t.Errorf("minted cookie rejected: %v", err)
			}
		})
	}
}

func TestLogoutAndStatusHandlers(t *testing.T) {
	a := newTestAuthenticator(t)

	status := httptest.NewRecorder()
	a.StatusHandler().ServeHTTP(status, httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil))
	if status.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", status.Code)
	}

	login := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req.Header.Set("Authorization", "Bearer "+testKeyAlpha)
	a.LoginHandler().ServeHTTP(login, req)
	cookies := login.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("login cookies = %v, want 1", cookies)
	}

	status = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	req.AddCookie(cookies[0])
	a.StatusHandler().ServeHTTP(status, req)
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"method":"session"`) {
		t.Errorf("session status = %d %s, want 200 session", status.Code, status.Body.String())
	}

	status = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	req.Header.Set("Authorization", "Bearer "+testKeyBeta)
	a.StatusHandler().ServeHTTP(status, req)
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"method":"bearer"`) {
		t.Errorf("bearer status = %d %s, want 200 bearer", status.Code, status.Body.String())
	}

	logout := httptest.NewRecorder()
	a.LogoutHandler().ServeHTTP(logout, httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil))
	if logout.Code != http.StatusOK {
		t.Fatalf("logout status = %d, want 200", logout.Code)
	}
	cleared := logout.Result().Cookies()
	if len(cleared) != 1 || cleared[0].Name != DefaultCookieName || cleared[0].MaxAge >= 0 {
		t.Fatalf("logout cookies = %v, want expired %s", cleared, DefaultCookieName)
	}
}

func TestRequireAuth(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	a := newTestAuthenticator(t, WithClock(func() time.Time { return now }))
	session := a.issueSession(now)

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("protected"))
	})
	handler := RequireAuth(a, next)

	tests := []struct {
		name       string
		authorize  string
		cookie     *http.Cookie
		auth       Authenticator
		wantStatus int
	}{
		{name: "no credentials", wantStatus: http.StatusUnauthorized},
		{name: "invalid bearer", authorize: "Bearer wrong", wantStatus: http.StatusUnauthorized},
		{name: "valid bearer", authorize: "Bearer " + testKeyAlpha, wantStatus: http.StatusOK},
		{name: "valid cookie", cookie: &http.Cookie{Name: DefaultCookieName, Value: session}, wantStatus: http.StatusOK},
		{name: "noop authenticator", auth: NoopAuthenticator{}, wantStatus: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := handler
			if tt.auth != nil {
				h = RequireAuth(tt.auth, next)
			}
			req := httptest.NewRequest(http.MethodGet, "/protected", nil)
			if tt.authorize != "" {
				req.Header.Set("Authorization", tt.authorize)
			}
			if tt.cookie != nil {
				req.AddCookie(tt.cookie)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantStatus == http.StatusUnauthorized {
				if got := rec.Header().Get("WWW-Authenticate"); got == "" {
					t.Error("missing WWW-Authenticate header")
				}
			}
		})
	}
}

func TestRequireAuthNilAuthenticator(t *testing.T) {
	rec := httptest.NewRecorder()
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	RequireAuth(nil, next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestRequireAPIKeyWithQueryKey(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	a := newTestAuthenticator(t, WithClock(func() time.Time { return now }))
	session := a.issueSession(now)

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("protected"))
	})
	handler := RequireAPIKeyWithQueryKey(a, next, "api_key")

	tests := []struct {
		name       string
		authorize  string
		query      string
		cookie     *http.Cookie
		auth       Authenticator
		wantStatus int
	}{
		{name: "valid query, no header", query: "api_key=" + testKeyAlpha, wantStatus: http.StatusOK},
		{name: "second valid query", query: "api_key=" + testKeyBeta, wantStatus: http.StatusOK},
		{name: "invalid query", query: "api_key=wrong", wantStatus: http.StatusUnauthorized},
		{name: "empty query", query: "api_key=", wantStatus: http.StatusUnauthorized},
		{name: "whitespace query", query: "api_key=%20", wantStatus: http.StatusUnauthorized},
		{name: "valid header, invalid query", authorize: "Bearer " + testKeyAlpha, query: "api_key=wrong", wantStatus: http.StatusOK},
		{name: "valid header, empty query", authorize: "Bearer " + testKeyAlpha, query: "api_key=", wantStatus: http.StatusOK},
		{name: "invalid header, valid query", authorize: "Bearer wrong", query: "api_key=" + testKeyAlpha, wantStatus: http.StatusUnauthorized},
		{name: "empty bearer header, valid query", authorize: "Bearer ", query: "api_key=" + testKeyAlpha, wantStatus: http.StatusUnauthorized},
		{name: "cookie only rejected", cookie: &http.Cookie{Name: DefaultCookieName, Value: session}, wantStatus: http.StatusUnauthorized},
		{name: "cookie plus valid query", cookie: &http.Cookie{Name: DefaultCookieName, Value: session}, query: "api_key=" + testKeyAlpha, wantStatus: http.StatusOK},
		{name: "no credentials", wantStatus: http.StatusUnauthorized},
		{name: "other query parameter ignored", query: "key=" + testKeyAlpha, wantStatus: http.StatusUnauthorized},
		{name: "noop authenticator", auth: NoopAuthenticator{}, wantStatus: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := handler
			if tt.auth != nil {
				h = RequireAPIKeyWithQueryKey(tt.auth, next, "api_key")
			}
			target := "/protected"
			if tt.query != "" {
				target += "?" + tt.query
			}
			req := httptest.NewRequest(http.MethodGet, target, nil)
			if tt.authorize != "" {
				req.Header.Set("Authorization", tt.authorize)
			}
			if tt.cookie != nil {
				req.AddCookie(tt.cookie)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantStatus == http.StatusUnauthorized {
				if got := rec.Header().Get("WWW-Authenticate"); got == "" {
					t.Error("missing WWW-Authenticate header")
				}
			}
		})
	}
}

func TestRequireAPIKeyWithQueryKeyNilAuthenticator(t *testing.T) {
	rec := httptest.NewRecorder()
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	RequireAPIKeyWithQueryKey(nil, next, "api_key").ServeHTTP(
		rec, httptest.NewRequest(http.MethodGet, "/?api_key="+testKeyAlpha, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestRequireAPIKeyWithQueryKeyDoesNotMutateRequest(t *testing.T) {
	a := newTestAuthenticator(t)
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, "/protected?api_key="+testKeyAlpha, nil)

	rec := httptest.NewRecorder()
	RequireAPIKeyWithQueryKey(a, next, "api_key").ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Errorf("original request Authorization = %q, want empty", got)
	}
	if got := req.URL.RawQuery; got != "api_key="+testKeyAlpha {
		t.Errorf("original request query = %q, want unchanged", got)
	}
}

func TestWithSecureCookies(t *testing.T) {
	a := newTestAuthenticator(t, WithSecureCookies(true))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req.Header.Set("Authorization", "Bearer "+testKeyAlpha)
	a.LoginHandler().ServeHTTP(rec, req)

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("cookies = %v, want one Secure cookie", cookies)
	}
}

func TestSessionRevocationOnLogout(t *testing.T) {
	a := newTestAuthenticator(t)

	login := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req.Header.Set("Authorization", "Bearer "+testKeyAlpha)
	a.LoginHandler().ServeHTTP(login, req)
	cookies := login.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("login cookies = %v, want 1", cookies)
	}
	stolen := cookies[0]

	// Valid before logout.
	checkReq := httptest.NewRequest(http.MethodGet, "/protected", nil)
	checkReq.AddCookie(stolen)
	if err := a.Authenticate(checkReq); err != nil {
		t.Fatalf("Authenticate before logout = %v, want nil", err)
	}

	// Logout revokes the session server-side.
	logout := httptest.NewRecorder()
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	logoutReq.AddCookie(stolen)
	a.LogoutHandler().ServeHTTP(logout, logoutReq)
	if logout.Code != http.StatusOK {
		t.Fatalf("logout status = %d, want 200", logout.Code)
	}

	if err := a.Authenticate(checkReq); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Authenticate after logout = %v, want ErrUnauthorized", err)
	}
}

func TestInvalidBearerNotRescuedBySessionCookie(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	a := newTestAuthenticator(t, WithClock(func() time.Time { return now }))
	session := a.issueSession(now)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	req.Header.Set("Authorization", "Bearer wrong-key")
	req.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: session})

	if err := a.Authenticate(req); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Authenticate() = %v, want ErrUnauthorized", err)
	}
	rec := httptest.NewRecorder()
	a.StatusHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("StatusHandler() = %d, want 401", rec.Code)
	}
}

func TestRequireAPIKeyRejectsSessionCookie(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	a := newTestAuthenticator(t, WithClock(func() time.Time { return now }))
	session := a.issueSession(now)

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := RequireAPIKey(a, next)

	cookieReq := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	cookieReq.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: session})
	cookieRec := httptest.NewRecorder()
	h.ServeHTTP(cookieRec, cookieReq)
	if cookieRec.Code != http.StatusUnauthorized {
		t.Fatalf("RequireAPIKey with session cookie = %d, want 401", cookieRec.Code)
	}

	bearerReq := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	bearerReq.Header.Set("Authorization", "Bearer "+testKeyAlpha)
	bearerRec := httptest.NewRecorder()
	h.ServeHTTP(bearerRec, bearerReq)
	if bearerRec.Code != http.StatusOK {
		t.Fatalf("RequireAPIKey with bearer = %d, want 200", bearerRec.Code)
	}
}

func TestSecureCookieAutoDetection(t *testing.T) {
	a := newTestAuthenticator(t)

	for _, tc := range []struct {
		name string
		prep func(*http.Request)
	}{
		{
			name: "direct TLS",
			prep: func(r *http.Request) { r.TLS = &tls.ConnectionState{} },
		},
		{
			name: "X-Forwarded-Proto https",
			prep: func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
			req.Header.Set("Authorization", "Bearer "+testKeyAlpha)
			tc.prep(req)
			rec := httptest.NewRecorder()
			a.LoginHandler().ServeHTTP(rec, req)
			cookies := rec.Result().Cookies()
			if len(cookies) != 1 || !cookies[0].Secure {
				t.Fatalf("cookies = %v, want one Secure cookie", cookies)
			}
		})
	}
}

func TestAuthRateLimiting(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	a := newTestAuthenticator(t,
		WithClock(func() time.Time { return now }),
		WithRateLimit(3, time.Minute),
	)

	// First 3 wrong attempts return 401; 4th wrong attempt returns 429.
	for i := range 3 {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"api_key":"wrong"}`))
		req.RemoteAddr = "10.0.0.5:12345"
		rec := httptest.NewRecorder()
		a.LoginHandler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
		}
	}

	blockedReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"api_key":"wrong"}`))
	blockedReq.RemoteAddr = "10.0.0.5:12345"
	blockedRec := httptest.NewRecorder()
	a.LoginHandler().ServeHTTP(blockedRec, blockedReq)
	if blockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked wrong-key status = %d, want 429", blockedRec.Code)
	}
	if blockedRec.Header().Get("Retry-After") == "" {
		t.Error("missing Retry-After header on 429")
	}

	// Same IP with valid credentials is NEVER locked out (even via RequireAuth / RequireAPIKey).
	protected := RequireAuth(a, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	validBearerReq := httptest.NewRequest(http.MethodGet, "/api/v1/files", nil)
	validBearerReq.RemoteAddr = "10.0.0.5:12345"
	validBearerReq.Header.Set("Authorization", "Bearer "+testKeyAlpha)
	validBearerRec := httptest.NewRecorder()
	protected.ServeHTTP(validBearerRec, validBearerReq)
	if validBearerRec.Code != http.StatusOK {
		t.Fatalf("valid Bearer while IP over failure budget = %d, want 200", validBearerRec.Code)
	}

	// Valid Bearer on RequireAPIKey must NOT reset the shared failure bucket.
	apiKeyHandler := RequireAPIKey(a, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	validMCPReq := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	validMCPReq.RemoteAddr = "10.0.0.5:12345"
	validMCPReq.Header.Set("Authorization", "Bearer "+testKeyAlpha)
	validMCPRec := httptest.NewRecorder()
	apiKeyHandler.ServeHTTP(validMCPRec, validMCPReq)
	if validMCPRec.Code != http.StatusOK {
		t.Fatalf("valid Bearer on RequireAPIKey while IP over failure budget = %d, want 200", validMCPRec.Code)
	}
	stillBlockedReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"api_key":"wrong"}`))
	stillBlockedReq.RemoteAddr = "10.0.0.5:12345"
	stillBlockedRec := httptest.NewRecorder()
	a.LoginHandler().ServeHTTP(stillBlockedRec, stillBlockedReq)
	if stillBlockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("wrong login after valid RequireAPIKey = %d, want 429 (bucket was reset)", stillBlockedRec.Code)
	}

	// Valid login succeeds while IP is over budget and resets the bucket.
	validLoginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"api_key":"`+testKeyAlpha+`"}`))
	validLoginReq.RemoteAddr = "10.0.0.5:12345"
	validLoginRec := httptest.NewRecorder()
	a.LoginHandler().ServeHTTP(validLoginRec, validLoginReq)
	if validLoginRec.Code != http.StatusOK {
		t.Fatalf("valid login while IP over failure budget = %d, want 200", validLoginRec.Code)
	}

	// Exhaust budget again on RequireAuth and confirm valid cookie stays 200 while bad attempts get 429.
	session := a.issueSession(now)
	for range 3 {
		badReq := httptest.NewRequest(http.MethodGet, "/api/v1/files", nil)
		badReq.RemoteAddr = "10.0.0.5:12345"
		badReq.Header.Set("Authorization", "Bearer wrong")
		badRec := httptest.NewRecorder()
		protected.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusUnauthorized {
			t.Fatalf("bad bearer status = %d, want 401", badRec.Code)
		}
	}
	overBudgetBad := httptest.NewRequest(http.MethodGet, "/api/v1/files", nil)
	overBudgetBad.RemoteAddr = "10.0.0.5:12345"
	overBudgetBad.Header.Set("Authorization", "Bearer wrong")
	overBudgetRec := httptest.NewRecorder()
	protected.ServeHTTP(overBudgetRec, overBudgetBad)
	if overBudgetRec.Code != http.StatusTooManyRequests {
		t.Fatalf("over-budget bad bearer status = %d, want 429", overBudgetRec.Code)
	}

	validCookieReq := httptest.NewRequest(http.MethodGet, "/api/v1/files", nil)
	validCookieReq.RemoteAddr = "10.0.0.5:12345"
	validCookieReq.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: session})
	validCookieRec := httptest.NewRecorder()
	protected.ServeHTTP(validCookieRec, validCookieReq)
	if validCookieRec.Code != http.StatusOK {
		t.Fatalf("valid cookie while IP over failure budget = %d, want 200", validCookieRec.Code)
	}

	// After the window expires, wrong attempts return 401 again (bucket aged out).
	now = now.Add(61 * time.Second)
	postWindowBad := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"api_key":"wrong"}`))
	postWindowBad.RemoteAddr = "10.0.0.5:12345"
	postWindowRec := httptest.NewRecorder()
	a.LoginHandler().ServeHTTP(postWindowRec, postWindowBad)
	if postWindowRec.Code != http.StatusUnauthorized {
		t.Fatalf("post-window wrong key status = %d, want 401", postWindowRec.Code)
	}
}
