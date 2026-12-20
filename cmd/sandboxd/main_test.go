package main

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ThinTake/sandboxd/internal/config"
)

const testAPIKey = "test-api-key"

func testConfig() *config.Config {
	cfg := config.Default()
	cfg.Auth.Mode = config.AuthModeBearer
	cfg.Auth.APIKeys = []string{testAPIKey}
	return cfg
}

func TestHealthzWithoutAuth(t *testing.T) {
	handler, err := newRouter(testConfig())
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", rec.Code)
	}
	if body := rec.Body.String(); body != "ok\n" {
		t.Fatalf("GET /healthz body = %q, want %q", body, "ok\n")
	}
}

func TestHealthzPostNotAllowed(t *testing.T) {
	handler, err := newRouter(testConfig())
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/healthz", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz status = %d, want 405", rec.Code)
	}
}

func TestBearerAuthFlow(t *testing.T) {
	handler, err := newRouter(testConfig())
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}

	request := func(method, path, body, bearer string) *http.Response {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, server.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	if resp := request(http.MethodGet, "/api/v1/auth/status", "", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", resp.StatusCode)
	}

	// The protected placeholder route must reject missing/invalid credentials.
	if resp := request(http.MethodPost, "/api/v1/auth/logout", "", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated logout = %d, want 401", resp.StatusCode)
	}
	if resp := request(http.MethodPost, "/api/v1/auth/logout", "", "wrong-key"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("invalid-bearer logout = %d, want 401", resp.StatusCode)
	}
	if resp := request(http.MethodPost, "/api/v1/auth/logout", "", testAPIKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated bearer logout = %d, want 200", resp.StatusCode)
	}

	if resp := request(http.MethodPost, "/api/v1/auth/login", `{"api_key":"wrong"}`, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("login with wrong key = %d, want 401", resp.StatusCode)
	}

	login := request(http.MethodPost, "/api/v1/auth/login", `{"api_key":"`+testAPIKey+`"}`, "")
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login = %d, want 200", login.StatusCode)
	}
	cookies := login.Cookies()
	var session *http.Cookie
	for _, cookie := range cookies {
		if cookie.Name == "sandboxd_session" {
			session = cookie
		}
	}
	if session == nil {
		t.Fatalf("login cookies = %v, want sandboxd_session", cookies)
	}
	if !session.HttpOnly || session.SameSite != http.SameSiteStrictMode {
		t.Errorf("session cookie flags = HttpOnly:%v SameSite:%v, want true/Strict", session.HttpOnly, session.SameSite)
	}

	status := request(http.MethodGet, "/api/v1/auth/status", "", "")
	if status.StatusCode != http.StatusOK {
		t.Fatalf("session status = %d, want 200", status.StatusCode)
	}
	body, _ := io.ReadAll(status.Body)
	if !strings.Contains(string(body), `"method":"session"`) {
		t.Errorf("session status body = %s, want method session", body)
	}

	// With a session cookie the protected route returns 200.
	if resp := request(http.MethodPost, "/api/v1/auth/logout", "", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated session logout = %d, want 200", resp.StatusCode)
	}
	if resp := request(http.MethodGet, "/api/v1/auth/status", "", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status after logout = %d, want 401", resp.StatusCode)
	}
}

func TestBearerLoginWithHeader(t *testing.T) {
	handler, err := newRouter(testConfig())
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d, want 200", rec.Code)
	}
	if len(rec.Result().Cookies()) != 1 {
		t.Fatalf("cookies = %v, want 1", rec.Result().Cookies())
	}
}

func TestAuthModeNone(t *testing.T) {
	cfg := config.Default()
	cfg.Auth.Mode = config.AuthModeNone
	cfg.Auth.APIKeys = nil

	handler, err := newRouter(cfg)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"mode":"none"`) {
		t.Errorf("status body = %s, want mode none", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("logout = %d, want 200", rec.Code)
	}
}

func TestNewRouterErrors(t *testing.T) {
	tests := []struct {
		name string
		cfg  *config.Config
	}{
		{
			name: "bearer without keys",
			cfg: func() *config.Config {
				cfg := config.Default()
				cfg.Auth.APIKeys = nil
				return cfg
			}(),
		},
		{
			name: "unsupported auth mode",
			cfg: func() *config.Config {
				cfg := config.Default()
				cfg.Auth.Mode = "oauth"
				return cfg
			}(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := newRouter(tt.cfg); err == nil {
				t.Fatal("newRouter() error = nil, want error")
			}
		})
	}
}

func TestCrossOriginProtectionOnWebAPI(t *testing.T) {
	cfg := testConfig()
	cfg.Server.WorkspaceDir = t.TempDir()
	handler, err := newRouter(cfg)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}

	for _, tc := range []struct {
		name         string
		secFetchSite string
		origin       string
		wantStatus   int
	}{
		{name: "cross-site blocked", secFetchSite: "cross-site", origin: "https://evil.example", wantStatus: http.StatusForbidden},
		{name: "same-site subdomain blocked", secFetchSite: "same-site", origin: "https://evil.trycloudflare.com", wantStatus: http.StatusForbidden},
		{name: "same-origin allowed", secFetchSite: "same-origin", origin: "http://example.com", wantStatus: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://example.com/api/v1/auth/login", strings.NewReader(`{"api_key":"`+testAPIKey+`"}`))
			req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
			req.Header.Set("Origin", tc.origin)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}
