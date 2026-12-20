package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
)

var (
	testRSAOnce sync.Once
	testRSAKey  *rsa.PrivateKey
)

func testSigningKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	testRSAOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		testRSAKey = key
	})
	return testRSAKey
}

func otherSigningKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	return key
}

type fakeAuthCode struct {
	nonce       string
	challenge   string
	redirectURI string
	clientID    string
}

type fakeOIDCProvider struct {
	server *httptest.Server
	key    *rsa.PrivateKey
	kid    string

	mu                   sync.Mutex
	codes                map[string]fakeAuthCode
	nonceOverride        string
	omitIDToken          bool
	authorizeIssOverride string
	metadataMutator      func(map[string]any)
	serveRFC8414         bool
	jwksFail             bool
	jwksRequests         int
	tokenRequests        int
}

func newFakeOIDCProvider(t *testing.T) *fakeOIDCProvider {
	t.Helper()
	p := &fakeOIDCProvider{
		key:          testSigningKey(t),
		kid:          "test-key",
		codes:        make(map[string]fakeAuthCode),
		serveRFC8414: true,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		serve := p.serveRFC8414
		p.mu.Unlock()
		if !serve {
			http.NotFound(w, r)
			return
		}
		p.handleMetadata(w, r)
	})
	mux.HandleFunc("/.well-known/openid-configuration", p.handleMetadata)
	mux.HandleFunc("/jwks", p.handleJWKS)
	mux.HandleFunc("/authorize", p.handleAuthorize)
	mux.HandleFunc("/token", p.handleToken)
	p.server = httptest.NewServer(mux)
	t.Cleanup(p.server.Close)
	return p
}

func (p *fakeOIDCProvider) handleMetadata(w http.ResponseWriter, _ *http.Request) {
	meta := map[string]any{
		"issuer":                                         p.server.URL,
		"authorization_endpoint":                         p.server.URL + "/authorize",
		"token_endpoint":                                 p.server.URL + "/token",
		"jwks_uri":                                       p.server.URL + "/jwks",
		"end_session_endpoint":                           p.server.URL + "/end_session",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code"},
		"code_challenge_methods_supported":               []string{"S256"},
		"id_token_signing_alg_values_supported":          []string{"RS256"},
		"access_token_signing_alg_values_supported":      []string{"RS256"},
		"backchannel_logout_supported":                   true,
		"backchannel_logout_session_supported":           true,
		"authorization_response_iss_parameter_supported": true,
		"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_basic", "client_secret_post"},
	}
	p.mu.Lock()
	mutator := p.metadataMutator
	p.mu.Unlock()
	if mutator != nil {
		mutator(meta)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(meta)
}

func (p *fakeOIDCProvider) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	p.jwksRequests++
	fail := p.jwksFail
	p.mu.Unlock()
	if fail {
		http.Error(w, "jwks unavailable", http.StatusInternalServerError)
		return
	}
	set := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key:       &p.key.PublicKey,
		KeyID:     p.kid,
		Algorithm: "RS256",
		Use:       "sig",
	}}}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(set)
}

func (p *fakeOIDCProvider) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("response_type") != "code" ||
		q.Get("client_id") == "" ||
		q.Get("redirect_uri") == "" ||
		q.Get("state") == "" ||
		q.Get("code_challenge") == "" ||
		q.Get("code_challenge_method") != "S256" ||
		!strings.Contains(q.Get("scope"), "openid") {
		http.Error(w, "invalid authorization request", http.StatusBadRequest)
		return
	}
	code, err := randomURLToken()
	if err != nil {
		http.Error(w, "code generation failed", http.StatusInternalServerError)
		return
	}
	p.mu.Lock()
	p.codes[code] = fakeAuthCode{
		nonce:       q.Get("nonce"),
		challenge:   q.Get("code_challenge"),
		redirectURI: q.Get("redirect_uri"),
		clientID:    q.Get("client_id"),
	}
	iss := p.server.URL
	if p.authorizeIssOverride != "" {
		iss = p.authorizeIssOverride
	}
	p.mu.Unlock()

	redirect, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	rq := redirect.Query()
	rq.Set("code", code)
	rq.Set("state", q.Get("state"))
	rq.Set("iss", iss)
	redirect.RawQuery = rq.Encode()
	http.Redirect(w, r, redirect.String(), http.StatusFound)
}

func (p *fakeOIDCProvider) handleToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, "invalid_request", "bad form")
		return
	}
	if r.PostForm.Get("grant_type") != "authorization_code" {
		writeOAuthError(w, "unsupported_grant_type", "want authorization_code")
		return
	}
	code := r.PostForm.Get("code")
	p.mu.Lock()
	p.tokenRequests++
	record, ok := p.codes[code]
	delete(p.codes, code)
	nonceOverride := p.nonceOverride
	omitIDToken := p.omitIDToken
	p.mu.Unlock()
	if !ok {
		writeOAuthError(w, "invalid_grant", "unknown code")
		return
	}
	if r.PostForm.Get("redirect_uri") != record.redirectURI {
		writeOAuthError(w, "invalid_grant", "redirect_uri mismatch")
		return
	}
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != record.challenge {
		writeOAuthError(w, "invalid_grant", "PKCE verifier mismatch")
		return
	}
	now := time.Now().UTC()
	nonce := record.nonce
	if nonceOverride != "" {
		nonce = nonceOverride
	}
	idClaims := jwt.MapClaims{
		"iss":   p.server.URL,
		"sub":   "user-1",
		"aud":   record.clientID,
		"exp":   now.Add(5 * time.Minute).Unix(),
		"iat":   now.Unix(),
		"sid":   "sid-1",
		"nonce": nonce,
	}
	idToken, err := p.signClaims(jwt.SigningMethodRS256, p.key, p.kid, idClaims)
	if err != nil {
		http.Error(w, "failed to sign id_token", http.StatusInternalServerError)
		return
	}
	response := map[string]any{
		"access_token": "access-token",
		"token_type":   "Bearer",
		"expires_in":   300,
	}
	if !omitIDToken {
		response["id_token"] = idToken
	}
	_ = json.NewEncoder(w).Encode(response)
}

func writeOAuthError(w http.ResponseWriter, code, description string) {
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": description})
}

func (p *fakeOIDCProvider) signClaims(method jwt.SigningMethod, key any, kid string, claims jwt.Claims) (string, error) {
	token := jwt.NewWithClaims(method, claims)
	if kid != "" {
		token.Header["kid"] = kid
	}
	return token.SignedString(key)
}

func (p *fakeOIDCProvider) signToken(t *testing.T, method jwt.SigningMethod, key any, kid string, claims jwt.Claims) string {
	t.Helper()
	signed, err := p.signClaims(method, key, kid, claims)
	if err != nil {
		t.Fatalf("sign JWT: %v", err)
	}
	return signed
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func newTestOIDCAuthenticator(t *testing.T, provider *fakeOIDCProvider, mutate func(*OIDCConfig), opts ...OIDCOption) (*OIDCAuthenticator, OIDCConfig) {
	t.Helper()
	cfg := OIDCConfig{
		Issuer:            provider.server.URL,
		ClientID:          "sandboxd-client",
		PublicURL:         "http://127.0.0.1:8080",
		Scopes:            []string{"openid", "profile", "email"},
		MCPScopes:         []string{"mcp:tools"},
		BackchannelLogout: true,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	a, err := NewOIDCAuthenticator(context.Background(), cfg, opts...)
	if err != nil {
		t.Fatalf("NewOIDCAuthenticator() error = %v", err)
	}
	return a, cfg
}

func serveHandler(t *testing.T, handler http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

type loginFlowResult struct {
	loginRec    *httptest.ResponseRecorder
	authURL     string
	stateCookie *http.Cookie
	callbackRec *httptest.ResponseRecorder
}

func runLoginFlow(t *testing.T, a *OIDCAuthenticator) loginFlowResult {
	t.Helper()
	loginReq := httptest.NewRequest(http.MethodGet, "http://sandboxd.test/api/v1/auth/oidc/login", nil)
	loginRec := serveHandler(t, a.LoginHandler(), loginReq)
	if loginRec.Code != http.StatusFound {
		t.Fatalf("login status = %d, want 302", loginRec.Code)
	}
	stateCookie := findCookie(loginRec.Result().Cookies(), oidcStateCookieName)
	if stateCookie == nil {
		t.Fatalf("login cookies = %v, want %s", loginRec.Result().Cookies(), oidcStateCookieName)
	}
	authURL := loginRec.Header().Get("Location")

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Get(authURL)
	if err != nil {
		t.Fatalf("GET authorize URL: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("authorize status = %d body=%s", resp.StatusCode, body)
	}
	callbackURL := resp.Header.Get("Location")
	callbackReq, err := http.NewRequest(http.MethodGet, callbackURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	callbackReq.AddCookie(stateCookie)
	callbackRec := serveHandler(t, a.CallbackHandler(), callbackReq)
	return loginFlowResult{
		loginRec:    loginRec,
		authURL:     authURL,
		stateCookie: stateCookie,
		callbackRec: callbackRec,
	}
}

func requestWithCookie(method, target string, cookie *http.Cookie) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return req
}

func TestOIDCLoginFlowAndRPInitiatedLogout(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	a, _ := newTestOIDCAuthenticator(t, provider, nil)

	flow := runLoginFlow(t, a)

	authURL, err := url.Parse(flow.authURL)
	if err != nil {
		t.Fatalf("parse auth URL: %v", err)
	}
	q := authURL.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != "sandboxd-client" {
		t.Errorf("authorization query = %v", q)
	}
	if q.Get("redirect_uri") != "http://127.0.0.1:8080/api/v1/auth/oidc/callback" {
		t.Errorf("redirect_uri = %q", q.Get("redirect_uri"))
	}
	if q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
		t.Errorf("PKCE params = challenge %q method %q", q.Get("code_challenge"), q.Get("code_challenge_method"))
	}
	if q.Get("nonce") == "" || q.Get("state") == "" || q.Get("state") != flow.stateCookie.Value {
		t.Errorf("state/nonce params = state %q nonce %q cookie %q", q.Get("state"), q.Get("nonce"), flow.stateCookie.Value)
	}
	if !strings.Contains(q.Get("scope"), "openid") {
		t.Errorf("scope = %q, want openid", q.Get("scope"))
	}
	if flow.stateCookie.HttpOnly != true || flow.stateCookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("state cookie flags = %+v", flow.stateCookie)
	}

	if flow.callbackRec.Code != http.StatusFound || flow.callbackRec.Header().Get("Location") != "/ui/" {
		t.Fatalf("callback status = %d location = %q body=%s", flow.callbackRec.Code, flow.callbackRec.Header().Get("Location"), flow.callbackRec.Body.String())
	}
	sessionCookie := findCookie(flow.callbackRec.Result().Cookies(), DefaultCookieName)
	if sessionCookie == nil {
		t.Fatalf("callback cookies = %v, want %s", flow.callbackRec.Result().Cookies(), DefaultCookieName)
	}
	if !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("session cookie flags = HttpOnly:%v SameSite:%v", sessionCookie.HttpOnly, sessionCookie.SameSite)
	}
	if clearState := findCookie(flow.callbackRec.Result().Cookies(), oidcStateCookieName); clearState == nil || clearState.MaxAge >= 0 {
		t.Errorf("state cookie not cleared: %+v", clearState)
	}

	authReq := requestWithCookie(http.MethodGet, "/api/v1/terminals", sessionCookie)
	if err := a.Authenticate(authReq); err != nil {
		t.Fatalf("Authenticate with session cookie: %v", err)
	}
	statusRec := serveHandler(t, a.StatusHandler(), requestWithCookie(http.MethodGet, "/api/v1/auth/status", sessionCookie))
	if statusRec.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d, want 200", statusRec.Code)
	}
	var statusBody map[string]any
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusBody); err != nil {
		t.Fatal(err)
	}
	if statusBody["authenticated"] != true || statusBody["method"] != "oidc" || statusBody["mode"] != "oidc" {
		t.Errorf("status body = %v", statusBody)
	}
	if statusBody["login_url"] != oidcLoginPath {
		t.Errorf("login_url = %v, want %s", statusBody["login_url"], oidcLoginPath)
	}

	unauthStatus := serveHandler(t, a.StatusHandler(), httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil))
	if unauthStatus.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthStatus.Code)
	}
	var unauthBody map[string]any
	_ = json.Unmarshal(unauthStatus.Body.Bytes(), &unauthBody)
	if unauthBody["mode"] != "oidc" || unauthBody["login_url"] != oidcLoginPath {
		t.Errorf("unauthenticated status body = %v", unauthBody)
	}

	logoutRec := serveHandler(t, a.LogoutHandler(), requestWithCookie(http.MethodPost, "/api/v1/auth/logout", sessionCookie))
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("logout status = %d, want 200", logoutRec.Code)
	}
	var logoutBody map[string]any
	if err := json.Unmarshal(logoutRec.Body.Bytes(), &logoutBody); err != nil {
		t.Fatal(err)
	}
	if logoutBody["authenticated"] != false {
		t.Errorf("logout body = %v", logoutBody)
	}
	redirectRaw, _ := logoutBody["redirect_url"].(string)
	if redirectRaw == "" {
		t.Fatalf("logout body = %v, want redirect_url", logoutBody)
	}
	redirectURL, err := url.Parse(redirectRaw)
	if err != nil {
		t.Fatalf("parse redirect_url: %v", err)
	}
	if redirectURL.Scheme+"://"+redirectURL.Host+redirectURL.Path != provider.server.URL+"/end_session" {
		t.Errorf("logout redirect target = %q", redirectRaw)
	}
	rq := redirectURL.Query()
	if rq.Get("id_token_hint") == "" || rq.Get("client_id") != "sandboxd-client" {
		t.Errorf("logout redirect query = %v", rq)
	}
	if rq.Get("post_logout_redirect_uri") != "http://127.0.0.1:8080/ui/login" {
		t.Errorf("post_logout_redirect_uri = %q", rq.Get("post_logout_redirect_uri"))
	}
	if err := a.Authenticate(requestWithCookie(http.MethodGet, "/api/v1/terminals", sessionCookie)); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("Authenticate after logout error = %v, want ErrUnauthorized", err)
	}
}

func TestOIDCDiscoveryFallbackAndMetadataValidation(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	provider.serveRFC8414 = false
	newTestOIDCAuthenticator(t, provider, nil)

	missingPKCE := newFakeOIDCProvider(t)
	missingPKCE.metadataMutator = func(meta map[string]any) {
		delete(meta, "code_challenge_methods_supported")
	}
	cfg := OIDCConfig{
		Issuer:    missingPKCE.server.URL,
		ClientID:  "sandboxd-client",
		PublicURL: "http://127.0.0.1:8080",
	}
	if _, err := NewOIDCAuthenticator(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "PKCE") {
		t.Fatalf("NewOIDCAuthenticator() error = %v, want PKCE error", err)
	}
}

func TestAuthorizationServerMetadataURLs(t *testing.T) {
	tests := []struct {
		issuer string
		want   []string
	}{
		{
			issuer: "https://auth.example.com",
			want: []string{
				"https://auth.example.com/.well-known/oauth-authorization-server",
				"https://auth.example.com/.well-known/openid-configuration",
			},
		},
		{
			issuer: "https://auth.example.com/",
			want: []string{
				"https://auth.example.com/.well-known/oauth-authorization-server",
				"https://auth.example.com/.well-known/openid-configuration",
			},
		},
		{
			issuer: "https://auth.example.com/tenant1",
			want: []string{
				"https://auth.example.com/.well-known/oauth-authorization-server/tenant1",
				"https://auth.example.com/.well-known/openid-configuration/tenant1",
				"https://auth.example.com/tenant1/.well-known/openid-configuration",
			},
		},
	}
	for _, tt := range tests {
		got := authorizationServerMetadataURLs(tt.issuer)
		if strings.Join(got, ",") != strings.Join(tt.want, ",") {
			t.Errorf("authorizationServerMetadataURLs(%q) = %v, want %v", tt.issuer, got, tt.want)
		}
	}
}

func TestOIDCCallbackRejectsInvalidStateIssuerAndNonce(t *testing.T) {
	t.Run("state mismatch", func(t *testing.T) {
		provider := newFakeOIDCProvider(t)
		a, _ := newTestOIDCAuthenticator(t, provider, nil)
		loginReq := httptest.NewRequest(http.MethodGet, "http://sandboxd.test/api/v1/auth/oidc/login", nil)
		loginRec := serveHandler(t, a.LoginHandler(), loginReq)
		liveCookie := findCookie(loginRec.Result().Cookies(), oidcStateCookieName)
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Get(loginRec.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		tamperedURL, _ := url.Parse(resp.Header.Get("Location"))
		q := tamperedURL.Query()
		q.Set("state", "wrong-state")
		tamperedURL.RawQuery = q.Encode()
		req := httptest.NewRequest(http.MethodGet, tamperedURL.String(), nil)
		req.AddCookie(liveCookie)
		rec := serveHandler(t, a.CallbackHandler(), req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("callback with wrong state status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("issuer mismatch", func(t *testing.T) {
		provider := newFakeOIDCProvider(t)
		provider.authorizeIssOverride = "https://evil.example"
		a, _ := newTestOIDCAuthenticator(t, provider, nil)
		flow := runLoginFlow(t, a)
		if flow.callbackRec.Code != http.StatusBadRequest {
			t.Fatalf("callback status = %d, want 400 (body %s)", flow.callbackRec.Code, flow.callbackRec.Body.String())
		}
		if findCookie(flow.callbackRec.Result().Cookies(), DefaultCookieName) != nil {
			t.Fatal("issuer mismatch minted a session cookie")
		}
	})

	t.Run("nonce mismatch", func(t *testing.T) {
		provider := newFakeOIDCProvider(t)
		provider.nonceOverride = "wrong-nonce"
		a, _ := newTestOIDCAuthenticator(t, provider, nil)
		flow := runLoginFlow(t, a)
		if flow.callbackRec.Code != http.StatusFound || flow.callbackRec.Header().Get("Location") != "/ui/login?error=oidc_failed" {
			t.Fatalf("callback status = %d location = %q, want redirect to login error", flow.callbackRec.Code, flow.callbackRec.Header().Get("Location"))
		}
		if findCookie(flow.callbackRec.Result().Cookies(), DefaultCookieName) != nil {
			t.Fatal("nonce mismatch minted a session cookie")
		}
	})

	t.Run("missing id_token", func(t *testing.T) {
		provider := newFakeOIDCProvider(t)
		provider.omitIDToken = true
		a, _ := newTestOIDCAuthenticator(t, provider, nil)
		flow := runLoginFlow(t, a)
		if flow.callbackRec.Code != http.StatusFound || flow.callbackRec.Header().Get("Location") != "/ui/login?error=oidc_failed" {
			t.Fatalf("callback status = %d location = %q, want login error", flow.callbackRec.Code, flow.callbackRec.Header().Get("Location"))
		}
	})
}

func postBackchannelLogout(t *testing.T, handler http.Handler, logoutToken string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{}
	if logoutToken != "" {
		form.Set("logout_token", logoutToken)
	}
	req := httptest.NewRequest(http.MethodPost, "http://sandboxd.test/api/v1/auth/oidc/backchannel-logout", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return serveHandler(t, handler, req)
}

func validLogoutClaims(provider *fakeOIDCProvider, sid, sub string) jwt.MapClaims {
	now := time.Now().UTC()
	return jwt.MapClaims{
		"iss":    provider.server.URL,
		"aud":    "sandboxd-client",
		"sub":    sub,
		"sid":    sid,
		"iat":    now.Unix(),
		"exp":    now.Add(2 * time.Minute).Unix(),
		"jti":    fmt.Sprintf("logout-%d", time.Now().UnixNano()),
		"events": map[string]any{backchannelLogoutEvent: map[string]any{}},
	}
}

func TestOIDCBackchannelLogout(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	a, _ := newTestOIDCAuthenticator(t, provider, nil)
	handler := a.BackchannelLogoutHandler()

	// A sid-targeted token logs out only that OP session; sub matching is
	// enforced when both claims are present.
	sessA := a.sessions.issue(time.Now(), sessionMeta{Subject: "user-a", OIDCSID: "sid-a"})
	sessB := a.sessions.issue(time.Now(), sessionMeta{Subject: "user-a", OIDCSID: "sid-b"})
	rec := postBackchannelLogout(t, handler, provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, validLogoutClaims(provider, "sid-a", "user-a")))
	if rec.Code != http.StatusOK {
		t.Fatalf("backchannel status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	if a.sessions.checkSession(sessA) {
		t.Fatal("sid-targeted backchannel logout did not revoke matching session")
	}
	if !a.sessions.checkSession(sessB) {
		t.Fatal("sid-targeted backchannel logout revoked a different session")
	}

	// sub-only token logs out every session for that subject.
	sessB2 := a.sessions.issue(time.Now(), sessionMeta{Subject: "user-a", OIDCSID: "sid-b2"})
	sessOther := a.sessions.issue(time.Now(), sessionMeta{Subject: "user-other", OIDCSID: "sid-other"})
	rec = postBackchannelLogout(t, handler, provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, validLogoutClaims(provider, "", "user-a")))
	if rec.Code != http.StatusOK {
		t.Fatalf("sub-only backchannel status = %d, want 200", rec.Code)
	}
	if a.sessions.checkSession(sessB) || a.sessions.checkSession(sessB2) {
		t.Fatal("sub-only backchannel logout left a session for the subject active")
	}
	if !a.sessions.checkSession(sessOther) {
		t.Fatal("sub-only backchannel logout revoked another subject's session")
	}

	// Unknown/empty session still succeeds.
	rec = postBackchannelLogout(t, handler, provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, validLogoutClaims(provider, "sid-unknown", "")))
	if rec.Code != http.StatusOK {
		t.Fatalf("unknown session backchannel status = %d, want 200", rec.Code)
	}
}

func TestOIDCBackchannelRejectsInvalidTokens(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	a, _ := newTestOIDCAuthenticator(t, provider, nil)
	handler := a.BackchannelLogoutHandler()
	otherKey := otherSigningKey(t)

	type testCase struct {
		name  string
		token func(t *testing.T) string
	}
	base := func() jwt.MapClaims {
		return validLogoutClaims(provider, "sid-invalid", "user-invalid")
	}
	noneToken := func() string {
		token := jwt.NewWithClaims(jwt.SigningMethodNone, base())
		token.Header["kid"] = provider.kid
		signed, err := token.SignedString(jwt.UnsafeAllowNoneSignatureType)
		if err != nil {
			panic(err)
		}
		return signed
	}

	tests := []testCase{
		{
			name: "wrong issuer",
			token: func(t *testing.T) string {
				claims := base()
				claims["iss"] = "https://wrong.example"
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "wrong audience",
			token: func(t *testing.T) string {
				claims := base()
				claims["aud"] = "other-client"
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "expired",
			token: func(t *testing.T) string {
				claims := base()
				now := time.Now().UTC()
				claims["iat"] = now.Add(-2 * time.Minute).Unix()
				claims["exp"] = now.Add(-time.Minute).Unix()
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "stale iat",
			token: func(t *testing.T) string {
				claims := base()
				claims["iat"] = time.Now().Add(-10 * time.Minute).Unix()
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "missing exp",
			token: func(t *testing.T) string {
				claims := base()
				delete(claims, "exp")
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "missing jti",
			token: func(t *testing.T) string {
				claims := base()
				delete(claims, "jti")
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "missing events",
			token: func(t *testing.T) string {
				claims := base()
				delete(claims, "events")
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "events not object",
			token: func(t *testing.T) string {
				claims := base()
				claims["events"] = map[string]any{backchannelLogoutEvent: "not-an-object"}
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "events null",
			token: func(t *testing.T) string {
				claims := base()
				claims["events"] = map[string]any{backchannelLogoutEvent: nil}
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "nonce present",
			token: func(t *testing.T) string {
				claims := base()
				claims["nonce"] = "forged"
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "missing sid and sub",
			token: func(t *testing.T) string {
				claims := base()
				delete(claims, "sid")
				delete(claims, "sub")
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "wrong signing key",
			token: func(t *testing.T) string {
				return provider.signToken(t, jwt.SigningMethodRS256, otherKey, provider.kid, base())
			},
		},
		{
			name: "unknown kid",
			token: func(t *testing.T) string {
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, "unknown-kid", base())
			},
		},
		{
			name: "alg none",
			token: func(t *testing.T) string {
				return noneToken()
			},
		},
		{
			name: "malformed",
			token: func(t *testing.T) string {
				return "not-a-jwt"
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session := a.sessions.issue(time.Now(), sessionMeta{Subject: "user-invalid", OIDCSID: "sid-invalid"})
			rec := postBackchannelLogout(t, handler, tt.token(t))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("backchannel status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}
			if !a.sessions.checkSession(session) {
				t.Fatal("invalid logout token revoked the session")
			}
		})
	}

	// Missing logout_token parameter is a bad request.
	rec := postBackchannelLogout(t, handler, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing logout_token status = %d, want 400", rec.Code)
	}
}

func TestOIDCBackchannelDisabled(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	a, _ := newTestOIDCAuthenticator(t, provider, func(cfg *OIDCConfig) {
		cfg.BackchannelLogout = false
	})
	rec := postBackchannelLogout(t, a.BackchannelLogoutHandler(), "anything")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled backchannel status = %d, want 404", rec.Code)
	}
}

func accessTokenClaims(provider *fakeOIDCProvider, aud, scope string) jwt.MapClaims {
	now := time.Now().UTC()
	return jwt.MapClaims{
		"iss":   provider.server.URL,
		"sub":   "user-1",
		"aud":   aud,
		"iat":   now.Unix(),
		"exp":   now.Add(5 * time.Minute).Unix(),
		"scope": scope,
	}
}

func callMCPBearer(t *testing.T, handler http.Handler, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://sandboxd.test/mcp", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return serveHandler(t, handler, req)
}

func TestOIDCMCPResourceMetadataAndAccessToken(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	a, _ := newTestOIDCAuthenticator(t, provider, nil)

	const resourceURL = "http://127.0.0.1:8080/mcp"
	const metadataURL = "http://127.0.0.1:8080/.well-known/oauth-protected-resource/mcp"
	meta := a.ResourceMetadata()
	if meta.Resource != resourceURL {
		t.Errorf("resource = %q, want %q", meta.Resource, resourceURL)
	}
	if len(meta.AuthorizationServers) != 1 || meta.AuthorizationServers[0] != provider.server.URL {
		t.Errorf("authorization_servers = %v", meta.AuthorizationServers)
	}
	if len(meta.ScopesSupported) != 1 || meta.ScopesSupported[0] != "mcp:tools" {
		t.Errorf("scopes_supported = %v", meta.ScopesSupported)
	}
	if len(meta.BearerMethodsSupported) != 1 || meta.BearerMethodsSupported[0] != "header" {
		t.Errorf("bearer_methods_supported = %v", meta.BearerMethodsSupported)
	}

	mux := http.NewServeMux()
	a.RegisterMCPMetadata(mux)
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		rec := serveHandler(t, mux, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Errorf("GET %s CORS header = %q, want *", path, rec.Header().Get("Access-Control-Allow-Origin"))
		}
		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got["resource"] != resourceURL {
			t.Errorf("GET %s resource = %v, want %q", path, got["resource"], resourceURL)
		}
		servers, _ := got["authorization_servers"].([]any)
		if len(servers) != 1 || servers[0] != provider.server.URL {
			t.Errorf("GET %s authorization_servers = %v", path, servers)
		}
	}

	wrapped := a.RequireMCPBearer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	validToken := provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, accessTokenClaims(provider, resourceURL, "mcp:tools read:files"))
	noHeader := callMCPBearer(t, wrapped, "")
	if noHeader.Code != http.StatusUnauthorized {
		t.Fatalf("no-token status = %d, want 401", noHeader.Code)
	}
	challenge := noHeader.Header().Get("WWW-Authenticate")
	if !strings.Contains(challenge, `resource_metadata="`+metadataURL+`"`) || !strings.Contains(challenge, `scope="mcp:tools"`) {
		t.Errorf("401 WWW-Authenticate = %q", challenge)
	}

	if rec := callMCPBearer(t, wrapped, validToken); rec.Code != http.StatusOK {
		t.Fatalf("valid token status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	insufficient := provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, accessTokenClaims(provider, resourceURL, "read:files"))
	rec := callMCPBearer(t, wrapped, insufficient)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("insufficient scope status = %d, want 403", rec.Code)
	}
	challenge = rec.Header().Get("WWW-Authenticate")
	if !strings.Contains(challenge, `error="insufficient_scope"`) || !strings.Contains(challenge, `scope="mcp:tools"`) {
		t.Errorf("403 WWW-Authenticate = %q", challenge)
	}

	scpClaims := accessTokenClaims(provider, resourceURL, "")
	delete(scpClaims, "scope")
	scpClaims["scp"] = []string{"mcp:tools"}
	scpToken := provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, scpClaims)
	if rec := callMCPBearer(t, wrapped, scpToken); rec.Code != http.StatusOK {
		t.Fatalf("scp array token status = %d, want 200", rec.Code)
	}

	invalidCases := []struct {
		name  string
		token func(t *testing.T) string
	}{
		{
			name: "wrong audience",
			token: func(t *testing.T) string {
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, accessTokenClaims(provider, "https://other.example/mcp", "mcp:tools"))
			},
		},
		{
			name: "wrong issuer",
			token: func(t *testing.T) string {
				claims := accessTokenClaims(provider, resourceURL, "mcp:tools")
				claims["iss"] = "https://wrong.example"
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "expired",
			token: func(t *testing.T) string {
				claims := accessTokenClaims(provider, resourceURL, "mcp:tools")
				now := time.Now().UTC()
				claims["iat"] = now.Add(-2 * time.Minute).Unix()
				claims["exp"] = now.Add(-time.Minute).Unix()
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "missing exp",
			token: func(t *testing.T) string {
				claims := accessTokenClaims(provider, resourceURL, "mcp:tools")
				delete(claims, "exp")
				return provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
			},
		},
		{
			name: "wrong signing key",
			token: func(t *testing.T) string {
				return provider.signToken(t, jwt.SigningMethodRS256, otherSigningKey(t), provider.kid, accessTokenClaims(provider, resourceURL, "mcp:tools"))
			},
		},
		{
			name: "logout token type",
			token: func(t *testing.T) string {
				token := jwt.NewWithClaims(jwt.SigningMethodRS256, accessTokenClaims(provider, resourceURL, "mcp:tools"))
				token.Header["kid"] = provider.kid
				token.Header["typ"] = "logout+jwt"
				signed, err := token.SignedString(provider.key)
				if err != nil {
					t.Fatal(err)
				}
				return signed
			},
		},
	}
	for _, tt := range invalidCases {
		t.Run(tt.name, func(t *testing.T) {
			rec := callMCPBearer(t, wrapped, tt.token(t))
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("invalid token status = %d, want 401 (body %s)", rec.Code, rec.Body.String())
			}
			if challenge := rec.Header().Get("WWW-Authenticate"); !strings.Contains(challenge, `error="invalid_token"`) {
				t.Errorf("WWW-Authenticate = %q, want invalid_token", challenge)
			}
		})
	}

	// Access tokens must be sent in the Authorization header; query parameters
	// and browser session cookies are not accepted.
	req := httptest.NewRequest(http.MethodPost, "http://sandboxd.test/mcp?access_token="+validToken, nil)
	if rec := serveHandler(t, wrapped, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("query token status = %d, want 401", rec.Code)
	}
	sessionCookie := &http.Cookie{Name: DefaultCookieName, Value: a.sessions.issue(time.Now(), sessionMeta{Subject: "user-1"})}
	req = requestWithCookie(http.MethodPost, "http://sandboxd.test/mcp", sessionCookie)
	if rec := serveHandler(t, wrapped, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("session cookie on /mcp status = %d, want 401", rec.Code)
	}
}

func TestOIDCMCPJWKSOutageReturnsServerError(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	current := time.Now().UTC()
	a, _ := newTestOIDCAuthenticator(t, provider, nil, WithOIDCClock(func() time.Time { return current }))
	wrapped := a.RequireMCPBearer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Cache is still within TTL (1m < 5m), past minRefresh (30s): bogus tokens
	// must return 401 (not 500) and respect the failed-refresh cooldown.
	current = current.Add(time.Minute)
	provider.mu.Lock()
	provider.jwksFail = true
	beforeRequests := provider.jwksRequests
	provider.mu.Unlock()
	bogus := provider.signToken(t, jwt.SigningMethodRS256, otherSigningKey(t), "unknown-kid", jwt.MapClaims{
		"iss":   provider.server.URL,
		"sub":   "user-1",
		"aud":   "http://127.0.0.1:8080/mcp",
		"iat":   current.Unix(),
		"exp":   current.Add(5 * time.Minute).Unix(),
		"scope": "mcp:tools",
	})
	if rec := callMCPBearer(t, wrapped, bogus); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bogus token during JWKS outage within TTL status = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
	if rec := callMCPBearer(t, wrapped, bogus); rec.Code != http.StatusUnauthorized {
		t.Fatalf("second bogus token during JWKS cooldown status = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
	provider.mu.Lock()
	gotRequests := provider.jwksRequests - beforeRequests
	provider.mu.Unlock()
	if gotRequests != 1 {
		t.Fatalf("JWKS requests during cooldown = %d, want 1", gotRequests)
	}

	// Once TTL expires, JWKS unavailability returns 500.
	current = current.Add(time.Hour)
	claims := jwt.MapClaims{
		"iss":   provider.server.URL,
		"sub":   "user-1",
		"aud":   "http://127.0.0.1:8080/mcp",
		"iat":   current.Unix(),
		"exp":   current.Add(5 * time.Minute).Unix(),
		"scope": "mcp:tools",
	}
	token := provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, claims)
	if rec := callMCPBearer(t, wrapped, token); rec.Code != http.StatusInternalServerError {
		t.Fatalf("JWKS outage status = %d, want 500 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestOIDCMCPClockSkewTolerance(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	a, _ := newTestOIDCAuthenticator(t, provider, nil)
	wrapped := a.RequireMCPBearer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	now := time.Now().UTC()
	slightlyExpired := provider.signToken(t, jwt.SigningMethodRS256, provider.key, provider.kid, jwt.MapClaims{
		"iss":   provider.server.URL,
		"sub":   "user-1",
		"aud":   "http://127.0.0.1:8080/mcp",
		"iat":   now.Add(-2 * time.Minute).Unix(),
		"exp":   now.Add(-10 * time.Second).Unix(),
		"scope": "mcp:tools",
	})
	if rec := callMCPBearer(t, wrapped, slightlyExpired); rec.Code != http.StatusOK {
		t.Fatalf("token within clock skew status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestOIDCLogoutWithoutEndSessionEndpoint(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	provider.metadataMutator = func(meta map[string]any) {
		delete(meta, "end_session_endpoint")
	}
	a, _ := newTestOIDCAuthenticator(t, provider, nil)
	flow := runLoginFlow(t, a)
	sessionCookie := findCookie(flow.callbackRec.Result().Cookies(), DefaultCookieName)
	if sessionCookie == nil {
		t.Fatal("login did not mint a session cookie")
	}
	logoutRec := serveHandler(t, a.LogoutHandler(), requestWithCookie(http.MethodPost, "/api/v1/auth/logout", sessionCookie))
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("logout status = %d, want 200", logoutRec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(logoutRec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["redirect_url"]; ok {
		t.Errorf("logout body = %v, did not expect redirect_url without end_session_endpoint", body)
	}
	if err := a.Authenticate(requestWithCookie(http.MethodGet, "/api/v1/terminals", sessionCookie)); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("Authenticate after logout error = %v, want ErrUnauthorized", err)
	}
}
