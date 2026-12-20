package main

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ThinTake/sandboxd/internal/config"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
)

func newTestOIDP(t *testing.T) (*httptest.Server, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	const kid = "cmd-test-key"
	mux := http.NewServeMux()
	var server *httptest.Server
	writeJSONResp := func(w http.ResponseWriter, payload any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
	}
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSONResp(w, map[string]any{
			"issuer":                                         server.URL,
			"authorization_endpoint":                         server.URL + "/authorize",
			"token_endpoint":                                 server.URL + "/token",
			"jwks_uri":                                       server.URL + "/jwks",
			"end_session_endpoint":                           server.URL + "/end_session",
			"response_types_supported":                       []string{"code"},
			"code_challenge_methods_supported":               []string{"S256"},
			"id_token_signing_alg_values_supported":          []string{"RS256"},
			"access_token_signing_alg_values_supported":      []string{"RS256"},
			"backchannel_logout_supported":                   true,
			"authorization_response_iss_parameter_supported": true,
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		writeJSONResp(w, map[string]any{
			"issuer":                                         server.URL,
			"authorization_endpoint":                         server.URL + "/authorize",
			"token_endpoint":                                 server.URL + "/token",
			"jwks_uri":                                       server.URL + "/jwks",
			"end_session_endpoint":                           server.URL + "/end_session",
			"response_types_supported":                       []string{"code"},
			"code_challenge_methods_supported":               []string{"S256"},
			"id_token_signing_alg_values_supported":          []string{"RS256"},
			"access_token_signing_alg_values_supported":      []string{"RS256"},
			"backchannel_logout_supported":                   true,
			"authorization_response_iss_parameter_supported": true,
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		writeJSONResp(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
			Key:       &key.PublicKey,
			KeyID:     kid,
			Algorithm: "RS256",
			Use:       "sig",
		}}})
	})
	server = httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server, key
}

func oidcTestConfig(issuer string) *config.Config {
	cfg := config.Default()
	cfg.Auth.Mode = config.AuthModeOIDC
	cfg.Auth.OIDC = config.OIDCConfig{
		Issuer:                issuer,
		ClientID:              "sandboxd-client",
		PublicURL:             "http://127.0.0.1:8080",
		Scopes:                []string{"openid", "profile", "email"},
		MCPAudience:           "http://127.0.0.1:8080/mcp",
		MCPScopes:             []string{"mcp:tools"},
		PostLogoutRedirectURI: "http://127.0.0.1:8080/ui/login",
		BackchannelLogout:     true,
	}
	return cfg
}

func signOIDCTestToken(t *testing.T, key *rsa.PrivateKey, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "cmd-test-key"
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign JWT: %v", err)
	}
	return signed
}

func TestOIDCModeWiring(t *testing.T) {
	idp, key := newTestOIDP(t)
	handler, err := newRouter(oidcTestConfig(idp.URL))
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	// Auth status advertises OIDC mode and the login URL.
	resp, err := http.Get(server.URL + "/api/v1/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	var statusBody map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&statusBody); err != nil {
		t.Fatal(err)
	}
	if statusBody["mode"] != "oidc" || statusBody["login_url"] != "/api/v1/auth/oidc/login" {
		t.Errorf("status body = %v", statusBody)
	}

	// Login redirects to the provider with PKCE.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	loginResp, err := noRedirect.Get(server.URL + "/api/v1/auth/oidc/login")
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusFound {
		t.Fatalf("login status = %d, want 302", loginResp.StatusCode)
	}
	loginLocation := loginResp.Header.Get("Location")
	if !strings.HasPrefix(loginLocation, idp.URL+"/authorize") || !strings.Contains(loginLocation, "code_challenge_method=S256") {
		t.Errorf("login Location = %q", loginLocation)
	}

	// Protected web API routes require the OIDC session cookie.
	apiResp, err := http.Get(server.URL + "/api/v1/terminals")
	if err != nil {
		t.Fatal(err)
	}
	apiResp.Body.Close()
	if apiResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/v1/terminals status = %d, want 401", apiResp.StatusCode)
	}

	// Protected Resource Metadata is served at both well-known locations.
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		metaResp, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		var meta map[string]any
		err = json.NewDecoder(metaResp.Body).Decode(&meta)
		metaResp.Body.Close()
		if err != nil {
			t.Fatalf("decode %s metadata: %v", path, err)
		}
		if metaResp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, metaResp.StatusCode)
		}
		if meta["resource"] != "http://127.0.0.1:8080/mcp" {
			t.Errorf("GET %s resource = %v", path, meta["resource"])
		}
		servers, _ := meta["authorization_servers"].([]any)
		if len(servers) != 1 || servers[0] != idp.URL {
			t.Errorf("GET %s authorization_servers = %v", path, servers)
		}
		scopes, _ := meta["scopes_supported"].([]any)
		if len(scopes) != 1 || scopes[0] != "mcp:tools" {
			t.Errorf("GET %s scopes_supported = %v", path, scopes)
		}
	}

	// MCP rejects unauthenticated requests with an RFC 9728 challenge.
	noAuthMCP, err := http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	noAuthMCP.Header.Set("Content-Type", "application/json")
	noAuthMCP.Header.Set("Accept", "application/json, text/event-stream")
	noAuthMCPResp, err := http.DefaultClient.Do(noAuthMCP)
	if err != nil {
		t.Fatal(err)
	}
	noAuthMCPResp.Body.Close()
	if noAuthMCPResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /mcp status = %d, want 401", noAuthMCPResp.StatusCode)
	}
	challenge := noAuthMCPResp.Header.Get("WWW-Authenticate")
	if !strings.Contains(challenge, `resource_metadata="http://127.0.0.1:8080/.well-known/oauth-protected-resource/mcp"`) ||
		!strings.Contains(challenge, `scope="mcp:tools"`) {
		t.Errorf("MCP WWW-Authenticate = %q", challenge)
	}

	// A valid OAuth access token opens the MCP handshake.
	now := time.Now().UTC()
	token := signOIDCTestToken(t, key, jwt.MapClaims{
		"iss":   idp.URL,
		"sub":   "user-1",
		"aud":   "http://127.0.0.1:8080/mcp",
		"iat":   now.Unix(),
		"exp":   now.Add(5 * time.Minute).Unix(),
		"scope": "mcp:tools",
	})
	if got := postMCPInitialize(t, server.URL+"/mcp", "Bearer "+token); got != http.StatusOK {
		t.Fatalf("POST /mcp with valid access token status = %d, want 200", got)
	}

	// Back-channel logout is mounted and rejects a missing logout_token.
	backchannelReq, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/auth/oidc/backchannel-logout", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	backchannelReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	backchannelResp, err := http.DefaultClient.Do(backchannelReq)
	if err != nil {
		t.Fatal(err)
	}
	backchannelResp.Body.Close()
	if backchannelResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("back-channel logout without token status = %d, want 400", backchannelResp.StatusCode)
	}
}
