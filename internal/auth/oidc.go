package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

const (
	oidcLoginPath        = "/api/v1/auth/oidc/login"
	oidcCallbackPath     = "/api/v1/auth/oidc/callback"
	oidcBackchannelPath  = "/api/v1/auth/oidc/backchannel-logout"
	oidcStateCookieName  = "sandboxd_oidc_state"
	oidcStateCookiePath  = "/api/v1/auth/oidc"
	oidcStateTTL         = 10 * time.Minute
	maxLoginStates       = 4096
	maxBackchannelBytes  = 64 << 10
	defaultOIDCScopeList = "openid profile email"
)

// OIDCConfig configures OpenID Connect web login and OAuth 2.1 MCP tokens.
type OIDCConfig struct {
	Issuer                string
	ClientID              string
	ClientSecret          string
	PublicURL             string
	Scopes                []string
	MCPAudience           string
	MCPScopes             []string
	PostLogoutRedirectURI string
	BackchannelLogout     bool
	SecureCookies         bool
}

// OIDCOption customizes an OIDCAuthenticator.
type OIDCOption func(*OIDCAuthenticator)

// WithOIDCHTTPClient overrides the HTTP client used for discovery, JWKS, and
// token exchange (tests only).
func WithOIDCHTTPClient(client *http.Client) OIDCOption {
	return func(a *OIDCAuthenticator) {
		if client != nil {
			a.httpClient = client
		}
	}
}

// WithOIDCClock overrides the clock used for token validation, logout token
// freshness, sessions, and JWKS cache expiry (tests only).
func WithOIDCClock(now func() time.Time) OIDCOption {
	return func(a *OIDCAuthenticator) {
		if now != nil {
			a.now = now
		}
	}
}

// WithOIDCSessionTTL overrides how long web sessions remain valid.
func WithOIDCSessionTTL(ttl time.Duration) OIDCOption {
	return func(a *OIDCAuthenticator) { a.sessionTTL = ttl }
}

// OIDCAuthenticator authenticates the web UI through the OIDC authorization
// code flow with PKCE and the MCP endpoint through OAuth 2.1 bearer access
// tokens verified against the provider's JWKS.
type OIDCAuthenticator struct {
	issuer                string
	clientID              string
	publicURL             string
	resourceURL           string
	resourceMetadataURL   string
	mcpAudience           string
	mcpScopes             []string
	postLogoutRedirectURI string
	endSessionEndpoint    string
	requireIssParameter   bool
	backchannelLogout     bool
	secureCookies         bool
	cookieName            string
	sessionTTL            time.Duration
	now                   func() time.Time
	httpClient            *http.Client
	oauth2Config          *oauth2.Config
	idTokenAlgs           []string
	accessTokenAlgs       []string
	verifier              *jwtVerifier
	sessions              *sessionManager
	loginStates           *loginStateStore
}

type oidcLoginState struct {
	nonce     string
	verifier  string
	expiresAt time.Time
}

type loginStateStore struct {
	mu      sync.Mutex
	entries map[string]oidcLoginState
}

func newLoginStateStore() *loginStateStore {
	return &loginStateStore{entries: make(map[string]oidcLoginState)}
}

func (s *loginStateStore) put(now time.Time, state string, entry oidcLoginState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, existing := range s.entries {
		if !now.Before(existing.expiresAt) {
			delete(s.entries, key)
		}
	}
	if len(s.entries) >= maxLoginStates {
		for key := range s.entries {
			delete(s.entries, key)
			break
		}
	}
	s.entries[state] = entry
}

func (s *loginStateStore) take(now time.Time, state string) (oidcLoginState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[state]
	delete(s.entries, state)
	if !ok || !now.Before(entry.expiresAt) {
		return oidcLoginState{}, false
	}
	return entry, true
}

// NewOIDCAuthenticator discovers the provider metadata, loads its JWKS, and
// builds the OIDC authenticator.
func NewOIDCAuthenticator(ctx context.Context, cfg OIDCConfig, opts ...OIDCOption) (*OIDCAuthenticator, error) {
	a := &OIDCAuthenticator{
		cookieName:    DefaultCookieName,
		sessionTTL:    DefaultSessionTTL,
		now:           time.Now,
		httpClient:    &http.Client{Timeout: 15 * time.Second},
		secureCookies: cfg.SecureCookies,
	}
	for _, opt := range opts {
		opt(a)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	issuer := strings.TrimSpace(cfg.Issuer)
	clientID := strings.TrimSpace(cfg.ClientID)
	publicURL := strings.TrimRight(strings.TrimSpace(cfg.PublicURL), "/")
	clientSecret := strings.TrimSpace(cfg.ClientSecret)
	if issuer == "" || clientID == "" || publicURL == "" {
		return nil, errors.New("oidc: issuer, client_id, and public_url are required")
	}
	if err := validateProviderEndpointURL(issuer); err != nil {
		return nil, fmt.Errorf("oidc: issuer: %w", err)
	}
	if err := validateProviderEndpointURL(publicURL); err != nil {
		return nil, fmt.Errorf("oidc: public_url: %w", err)
	}
	if parsed, err := url.Parse(publicURL); err != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("oidc: public_url must not include a query or fragment")
	}

	scopes := normalizeStringList(cfg.Scopes)
	if len(scopes) == 0 {
		scopes = strings.Fields(defaultOIDCScopeList)
	}
	if !containsStringValue(scopes, "openid") {
		return nil, errors.New(`oidc: scopes must include "openid"`)
	}
	mcpAudience := strings.TrimSpace(cfg.MCPAudience)
	if mcpAudience == "" {
		mcpAudience = publicURL + "/mcp"
	}
	mcpScopes := normalizeStringList(cfg.MCPScopes)
	postLogoutRedirectURI := strings.TrimSpace(cfg.PostLogoutRedirectURI)
	if postLogoutRedirectURI == "" {
		postLogoutRedirectURI = publicURL + "/ui/login"
	}
	if err := validateProviderEndpointURL(postLogoutRedirectURI); err != nil {
		return nil, fmt.Errorf("oidc: post_logout_redirect_uri: %w", err)
	}

	metadata, err := discoverOIDCProvider(ctx, issuer, a.httpClient)
	if err != nil {
		return nil, err
	}
	idTokenAlgs, err := selectSigningAlgs(metadata.IDTokenSigningAlgValuesSupported, []string{"RS256"})
	if err != nil {
		return nil, fmt.Errorf("oidc: id_token signing algorithms: %w", err)
	}
	accessTokenAlgs, err := selectSigningAlgs(metadata.AccessTokenSigningAlgValuesSupported, supportedSigningAlgs)
	if err != nil {
		return nil, fmt.Errorf("oidc: access token signing algorithms: %w", err)
	}
	jwks := newJWKSCache(metadata.JWKSURI, a.httpClient, a.now)
	if _, err := jwks.get(ctx, false); err != nil {
		return nil, fmt.Errorf("oidc: load signing keys: %w", err)
	}
	sessions, err := newSessionManager(a.cookieName, a.sessionTTL, a.secureCookies, a.now)
	if err != nil {
		return nil, err
	}

	a.issuer = issuer
	a.clientID = clientID
	a.publicURL = publicURL
	a.resourceURL = publicURL + "/mcp"
	a.resourceMetadataURL = publicURL + "/.well-known/oauth-protected-resource/mcp"
	a.mcpAudience = mcpAudience
	a.mcpScopes = mcpScopes
	a.postLogoutRedirectURI = postLogoutRedirectURI
	a.endSessionEndpoint = metadata.EndSessionEndpoint
	a.requireIssParameter = metadata.AuthorizationResponseIssParameterSupported
	a.backchannelLogout = cfg.BackchannelLogout
	a.oauth2Config = &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:  metadata.AuthorizationEndpoint,
			TokenURL: metadata.TokenEndpoint,
		},
		RedirectURL: publicURL + oidcCallbackPath,
		Scopes:      scopes,
	}
	a.idTokenAlgs = idTokenAlgs
	a.accessTokenAlgs = accessTokenAlgs
	a.verifier = &jwtVerifier{jwks: jwks, now: a.now}
	a.sessions = sessions
	a.loginStates = newLoginStateStore()

	if cfg.BackchannelLogout && !metadata.BackchannelLogoutSupported {
		slog.Warn("oidc: back-channel logout enabled but provider metadata does not advertise backchannel_logout_supported", "issuer", issuer)
	}
	return a, nil
}

// Authenticate accepts only a valid browser session cookie.
func (a *OIDCAuthenticator) Authenticate(r *http.Request) error {
	cookie, err := r.Cookie(a.cookieName)
	if err != nil {
		return ErrUnauthorized
	}
	if !a.sessions.checkSession(cookie.Value) {
		return ErrUnauthorized
	}
	return nil
}

// LoginHandler starts the authorization code + PKCE flow.
func (a *OIDCAuthenticator) LoginHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state, err := randomURLToken()
		if err != nil {
			http.Error(w, "failed to create login state", http.StatusInternalServerError)
			return
		}
		nonce, err := randomURLToken()
		if err != nil {
			http.Error(w, "failed to create login nonce", http.StatusInternalServerError)
			return
		}
		verifier, err := randomURLToken()
		if err != nil {
			http.Error(w, "failed to create PKCE verifier", http.StatusInternalServerError)
			return
		}
		now := a.now()
		a.loginStates.put(now, state, oidcLoginState{
			nonce:     nonce,
			verifier:  verifier,
			expiresAt: now.Add(oidcStateTTL),
		})
		http.SetCookie(w, a.stateCookie(r, state, int(oidcStateTTL.Seconds())))
		w.Header().Set("Cache-Control", "no-store")
		authURL := a.oauth2Config.AuthCodeURL(
			state,
			oauth2.SetAuthURLParam("nonce", nonce),
			oauth2.S256ChallengeOption(verifier),
		)
		http.Redirect(w, r, authURL, http.StatusFound)
	})
}

type oidcIDTokenClaims struct {
	jwt.RegisteredClaims
	Nonce string `json:"nonce"`
	Sid   string `json:"sid"`
	Azp   string `json:"azp"`
}

// CallbackHandler completes the authorization code flow and mints the web
// session cookie.
func (a *OIDCAuthenticator) CallbackHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		query := r.URL.Query()
		state := query.Get("state")
		stateCookie, err := r.Cookie(oidcStateCookieName)
		http.SetCookie(w, a.stateCookie(r, "", -1))
		if err != nil || state == "" || subtle.ConstantTimeCompare([]byte(stateCookie.Value), []byte(state)) != 1 {
			http.Error(w, "invalid oauth state", http.StatusBadRequest)
			return
		}
		loginState, ok := a.loginStates.take(a.now(), state)
		if !ok {
			http.Error(w, "invalid or expired oauth state", http.StatusBadRequest)
			return
		}
		if responseIss := query.Get("iss"); a.requireIssParameter {
			if responseIss != a.issuer {
				slog.Warn("oidc: authorization response issuer mismatch", "iss", responseIss)
				http.Error(w, "invalid issuer in authorization response", http.StatusBadRequest)
				return
			}
		} else if responseIss != "" && responseIss != a.issuer {
			slog.Warn("oidc: authorization response issuer mismatch", "iss", responseIss)
			http.Error(w, "invalid issuer in authorization response", http.StatusBadRequest)
			return
		}
		if providerErr := query.Get("error"); providerErr != "" {
			slog.Warn("oidc: provider rejected login", "error", providerErr, "error_description", query.Get("error_description"))
			redirectLoginError(w, r)
			return
		}
		code := query.Get("code")
		if code == "" {
			slog.Warn("oidc: callback missing authorization code")
			redirectLoginError(w, r)
			return
		}

		ctx := context.WithValue(r.Context(), oauth2.HTTPClient, a.httpClient)
		token, err := a.oauth2Config.Exchange(ctx, code, oauth2.VerifierOption(loginState.verifier))
		if err != nil {
			slog.Warn("oidc: authorization code exchange failed", "error", err)
			redirectLoginError(w, r)
			return
		}
		rawIDToken, ok := token.Extra("id_token").(string)
		if !ok || rawIDToken == "" {
			slog.Warn("oidc: token response missing id_token")
			redirectLoginError(w, r)
			return
		}
		claims, err := a.verifyIDToken(ctx, rawIDToken, loginState.nonce)
		if err != nil {
			slog.Warn("oidc: id_token validation failed", "error", err)
			redirectLoginError(w, r)
			return
		}

		meta := sessionMeta{Subject: claims.Subject, OIDCSID: claims.Sid}
		if a.endSessionEndpoint != "" {
			meta.IDToken = rawIDToken
		}
		http.SetCookie(w, a.sessions.sessionCookie(r, a.sessions.issue(a.now(), meta)))
		http.Redirect(w, r, "/ui/", http.StatusFound)
	})
}

func (a *OIDCAuthenticator) verifyIDToken(ctx context.Context, rawIDToken, expectedNonce string) (*oidcIDTokenClaims, error) {
	verified, _, err := a.verifier.verify(ctx, rawIDToken, func() jwt.Claims {
		return &oidcIDTokenClaims{}
	}, a.idTokenAlgs,
		jwt.WithExpirationRequired(),
		jwt.WithIssuer(a.issuer),
		jwt.WithAudience(a.clientID),
		jwt.WithIssuedAt(),
	)
	if err != nil {
		return nil, err
	}
	claims := verified.(*oidcIDTokenClaims)
	if claims.IssuedAt == nil {
		return nil, errors.New("id_token missing iat")
	}
	if claims.Subject == "" {
		return nil, errors.New("id_token missing sub")
	}
	if len(claims.Audience) > 1 || claims.Azp != "" {
		if claims.Azp != a.clientID {
			return nil, errors.New("id_token azp does not match client_id")
		}
	}
	if subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(expectedNonce)) != 1 {
		return nil, errors.New("id_token nonce mismatch")
	}
	return claims, nil
}

// StatusHandler reports whether the request carries a valid OIDC session.
func (a *OIDCAuthenticator) StatusHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{
			"mode":      "oidc",
			"login_url": oidcLoginPath,
		}
		if a.Authenticate(r) != nil {
			body["authenticated"] = false
			writeJSON(w, http.StatusUnauthorized, body)
			return
		}
		body["authenticated"] = true
		body["method"] = "oidc"
		writeJSON(w, http.StatusOK, body)
	})
}

// LogoutHandler revokes the local session and, when RP-initiated logout is
// available, returns the provider's end_session_endpoint URL to redirect to.
func (a *OIDCAuthenticator) LogoutHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var entry sessionEntry
		if cookie, err := r.Cookie(a.cookieName); err == nil {
			entry, _ = a.sessions.revokeSession(cookie.Value)
		}
		http.SetCookie(w, a.sessions.clearSessionCookie(r))
		payload := map[string]any{"authenticated": false}
		if a.endSessionEndpoint != "" && entry.idToken != "" {
			if redirectURL, err := a.rpLogoutURL(entry.idToken); err == nil {
				payload["redirect_url"] = redirectURL
			} else {
				slog.Warn("oidc: could not build RP-initiated logout URL", "error", err)
			}
		}
		writeJSON(w, http.StatusOK, payload)
	})
}

func (a *OIDCAuthenticator) rpLogoutURL(idTokenHint string) (string, error) {
	endpoint, err := url.Parse(a.endSessionEndpoint)
	if err != nil {
		return "", err
	}
	query := endpoint.Query()
	query.Set("id_token_hint", idTokenHint)
	query.Set("client_id", a.clientID)
	if a.postLogoutRedirectURI != "" {
		query.Set("post_logout_redirect_uri", a.postLogoutRedirectURI)
	}
	endpoint.RawQuery = query.Encode()
	return endpoint.String(), nil
}

type oidcLogoutTokenClaims struct {
	jwt.RegisteredClaims
	Sid    string                     `json:"sid"`
	Events map[string]json.RawMessage `json:"events"`
	Nonce  json.RawMessage            `json:"nonce"`
}

// BackchannelLogoutHandler handles OIDC Back-Channel Logout requests from the
// provider. The logout token authenticates the request; no cookie is used.
func (a *OIDCAuthenticator) BackchannelLogoutHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !a.backchannelLogout {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBackchannelBytes)
		if err := r.ParseForm(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":             "invalid_request",
				"error_description": "malformed logout request",
			})
			return
		}
		logoutToken := r.PostForm.Get("logout_token")
		if logoutToken == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":             "invalid_request",
				"error_description": "missing logout_token",
			})
			return
		}
		claims, err := a.verifyLogoutToken(r.Context(), logoutToken)
		if err != nil {
			if errors.Is(err, errKeySetUnavailable) {
				slog.Warn("oidc: back-channel logout could not verify token", "error", err)
				writeJSON(w, http.StatusInternalServerError, map[string]any{
					"error":             "server_error",
					"error_description": "unable to verify logout token",
				})
				return
			}
			slog.Debug("oidc: rejected back-channel logout token", "error", err)
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":             "invalid_request",
				"error_description": "invalid logout_token",
			})
			return
		}
		a.sessions.revokeByOIDC(claims.Sid, claims.Subject)
		w.WriteHeader(http.StatusOK)
	})
}

func (a *OIDCAuthenticator) verifyLogoutToken(ctx context.Context, raw string) (*oidcLogoutTokenClaims, error) {
	verified, _, err := a.verifier.verify(ctx, raw, func() jwt.Claims {
		return &oidcLogoutTokenClaims{}
	}, a.idTokenAlgs,
		jwt.WithExpirationRequired(),
		jwt.WithIssuer(a.issuer),
		jwt.WithAudience(a.clientID),
		jwt.WithIssuedAt(),
	)
	if err != nil {
		return nil, err
	}
	claims := verified.(*oidcLogoutTokenClaims)
	if claims.IssuedAt == nil || claims.ExpiresAt == nil {
		return nil, errors.New("logout token missing iat or exp")
	}
	if claims.ID == "" {
		return nil, errors.New("logout token missing jti")
	}
	if a.now().Sub(claims.IssuedAt.Time) > logoutTokenAge {
		return nil, errors.New("logout token iat is too old")
	}
	if len(claims.Nonce) > 0 {
		return nil, errors.New("logout token must not contain nonce")
	}
	if claims.Sid == "" && claims.Subject == "" {
		return nil, errors.New("logout token missing sid and sub")
	}
	rawEvent, ok := claims.Events[backchannelLogoutEvent]
	if !ok {
		return nil, errors.New("logout token missing backchannel-logout event")
	}
	var eventObject map[string]json.RawMessage
	if err := json.Unmarshal(rawEvent, &eventObject); err != nil || eventObject == nil {
		return nil, errors.New("backchannel-logout event must be a JSON object")
	}
	return claims, nil
}

type oauthAccessTokenClaims struct {
	jwt.RegisteredClaims
	Scope    string          `json:"scope"`
	Scp      json.RawMessage `json:"scp"`
	ClientID string          `json:"client_id"`
}

// VerifyAccessToken verifies an OAuth 2.1 access token for the MCP endpoint.
func (a *OIDCAuthenticator) VerifyAccessToken(ctx context.Context, rawToken string, _ *http.Request) (*mcpauth.TokenInfo, error) {
	verified, tok, err := a.verifier.verify(ctx, rawToken, func() jwt.Claims {
		return &oauthAccessTokenClaims{}
	}, a.accessTokenAlgs,
		jwt.WithExpirationRequired(),
		jwt.WithIssuer(a.issuer),
		jwt.WithAudience(a.mcpAudience),
		jwt.WithIssuedAt(),
	)
	if err != nil {
		if errors.Is(err, errKeySetUnavailable) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", mcpauth.ErrInvalidToken, err)
	}
	if tok != nil {
		if typ, _ := tok.Header["typ"].(string); strings.EqualFold(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(typ)), "application/"), "logout+jwt") ||
			strings.EqualFold(strings.TrimSpace(typ), "id_token") {
			return nil, fmt.Errorf("%w: unsupported token type", mcpauth.ErrInvalidToken)
		}
	}
	claims := verified.(*oauthAccessTokenClaims)
	if claims.ExpiresAt == nil {
		return nil, fmt.Errorf("%w: access token missing exp", mcpauth.ErrInvalidToken)
	}
	return &mcpauth.TokenInfo{
		Scopes:     parseAccessTokenScopes(claims.Scope, claims.Scp),
		Expiration: claims.ExpiresAt.Time,
		UserID:     claims.Subject,
		Extra: map[string]any{
			"client_id": claims.ClientID,
		},
	}, nil
}

// RequireMCPBearer wraps the MCP handler with OAuth 2.1 bearer validation and
// RFC 9728 / RFC 6750 WWW-Authenticate challenges.
func (a *OIDCAuthenticator) RequireMCPBearer(next http.Handler) http.Handler {
	opts := &mcpauth.RequireBearerTokenOptions{
		ResourceMetadataURL: a.resourceMetadataURL,
		Scopes:              append([]string(nil), a.mcpScopes...),
	}
	return mcpauth.RequireBearerToken(a.VerifyAccessToken, opts)(next)
}

// ResourceMetadata returns the RFC 9728 Protected Resource Metadata document
// for the MCP endpoint.
func (a *OIDCAuthenticator) ResourceMetadata() *oauthex.ProtectedResourceMetadata {
	return &oauthex.ProtectedResourceMetadata{
		Resource:               a.resourceURL,
		AuthorizationServers:   []string{a.issuer},
		ScopesSupported:        append([]string(nil), a.mcpScopes...),
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "sandboxd",
	}
}

// RegisterMCPMetadata mounts the Protected Resource Metadata handlers at both
// the MCP path-specific and root well-known locations.
func (a *OIDCAuthenticator) RegisterMCPMetadata(mux *http.ServeMux) {
	handler := mcpauth.ProtectedResourceMetadataHandler(a.ResourceMetadata())
	mux.Handle("/.well-known/oauth-protected-resource", handler)
	mux.Handle("/.well-known/oauth-protected-resource/mcp", handler)
}

func (a *OIDCAuthenticator) stateCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	expires := a.now().Add(oidcStateTTL)
	if maxAge < 0 {
		expires = time.Unix(1, 0).UTC()
	}
	return &http.Cookie{
		Name:     oidcStateCookieName,
		Value:    value,
		Path:     oidcStateCookiePath,
		MaxAge:   maxAge,
		Expires:  expires,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   a.secureCookies || requestIsHTTPS(r),
	}
}

func redirectLoginError(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/ui/login?error=oidc_failed", http.StatusFound)
}

func randomURLToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func parseAccessTokenScopes(scope string, scp json.RawMessage) []string {
	if strings.TrimSpace(scope) != "" {
		return strings.Fields(scope)
	}
	if len(scp) == 0 {
		return nil
	}
	var single string
	if err := json.Unmarshal(scp, &single); err == nil {
		return strings.Fields(single)
	}
	var many []string
	if err := json.Unmarshal(scp, &many); err == nil {
		var out []string
		for _, value := range many {
			out = append(out, strings.Fields(value)...)
		}
		return out
	}
	return nil
}

func normalizeStringList(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func containsStringValue(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
