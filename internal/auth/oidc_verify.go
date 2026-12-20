package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

const (
	maxMetadataBytes = 1 << 20 // 1 MiB
	jwtClockSkew     = 30 * time.Second
	logoutTokenAge   = 5 * time.Minute
	jwksCacheTTL     = 5 * time.Minute
	jwksMinRefresh   = 30 * time.Second

	backchannelLogoutEvent = "http://schemas.openid.net/event/backchannel-logout"
)

var supportedSigningAlgs = []string{
	"RS256", "RS384", "RS512",
	"ES256", "ES384", "ES512",
	"PS256", "PS384", "PS512",
	"EdDSA",
}

var errKeySetUnavailable = errors.New("oidc: signing keys unavailable")

type oidcProviderMetadata struct {
	oauthex.AuthServerMeta
	EndSessionEndpoint                   string   `json:"end_session_endpoint"`
	BackchannelLogoutSupported           bool     `json:"backchannel_logout_supported"`
	BackchannelLogoutSessionSupported    bool     `json:"backchannel_logout_session_supported"`
	IDTokenSigningAlgValuesSupported     []string `json:"id_token_signing_alg_values_supported"`
	AccessTokenSigningAlgValuesSupported []string `json:"access_token_signing_alg_values_supported"`
}

type httpStatusError struct {
	code int
}

func (e httpStatusError) Error() string {
	return fmt.Sprintf("unexpected status %d", e.code)
}

// discoverOIDCProvider fetches authorization server metadata in the priority
// order required by MCP: RFC 8414 first, then OIDC Discovery with path
// insertion and finally OIDC Discovery path appending.
func discoverOIDCProvider(ctx context.Context, issuer string, client *http.Client) (*oidcProviderMetadata, error) {
	if parsed, err := url.Parse(issuer); err != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("oidc: issuer %q must be an absolute URL without query or fragment", issuer)
	}
	var metadata oidcProviderMetadata
	found := false
	for _, candidate := range authorizationServerMetadataURLs(issuer) {
		if err := validateProviderEndpointURL(candidate); err != nil {
			return nil, fmt.Errorf("oidc: discover authorization server metadata: %w", err)
		}
		err := getJSONLimited(ctx, client, candidate, &metadata)
		if err != nil {
			var statusErr httpStatusError
			if errors.As(err, &statusErr) && statusErr.code >= 400 && statusErr.code < 500 {
				continue
			}
			return nil, fmt.Errorf("oidc: read authorization server metadata: %w", err)
		}
		found = true
		break
	}
	if !found {
		return nil, errors.New("oidc: no authorization server metadata found")
	}
	if metadata.Issuer != issuer {
		return nil, fmt.Errorf("oidc: metadata issuer %q does not match configured issuer %q", metadata.Issuer, issuer)
	}
	if metadata.AuthorizationEndpoint == "" || metadata.TokenEndpoint == "" || metadata.JWKSURI == "" {
		return nil, errors.New("oidc: authorization server metadata is missing required endpoints")
	}
	for name, raw := range map[string]string{
		"authorization_endpoint": metadata.AuthorizationEndpoint,
		"token_endpoint":         metadata.TokenEndpoint,
		"jwks_uri":               metadata.JWKSURI,
		"end_session_endpoint":   metadata.EndSessionEndpoint,
	} {
		if raw == "" {
			continue
		}
		if err := validateProviderEndpointURL(raw); err != nil {
			return nil, fmt.Errorf("oidc: %s: %w", name, err)
		}
	}
	if !slices.Contains(metadata.CodeChallengeMethodsSupported, "S256") {
		return nil, errors.New("oidc: authorization server metadata does not advertise PKCE S256")
	}
	return &metadata, nil
}

func authorizationServerMetadataURLs(issuer string) []string {
	base, err := url.Parse(issuer)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil
	}
	issuerPath := strings.Trim(base.Path, "/")
	build := func(path string) string {
		u := *base
		u.Path = path
		u.RawQuery = ""
		u.Fragment = ""
		return u.String()
	}
	if issuerPath == "" {
		return []string{
			build("/.well-known/oauth-authorization-server"),
			build("/.well-known/openid-configuration"),
		}
	}
	return []string{
		build("/.well-known/oauth-authorization-server/" + issuerPath),
		build("/.well-known/openid-configuration/" + issuerPath),
		build("/" + issuerPath + "/.well-known/openid-configuration"),
	}
}

func validateProviderEndpointURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !u.IsAbs() || u.Host == "" {
		return errors.New("must be an absolute URL")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHostname(u.Hostname())) {
		return errors.New("must use https (plain http is allowed only for loopback)")
	}
	return nil
}

func isLoopbackHostname(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func getJSONLimited(ctx context.Context, client *http.Client, rawURL string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return httpStatusError{code: resp.StatusCode}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxMetadataBytes)).Decode(dst); err != nil {
		return err
	}
	return nil
}

func selectSigningAlgs(advertised, defaults []string) ([]string, error) {
	source := advertised
	if len(source) == 0 {
		source = defaults
	}
	seen := make(map[string]bool, len(source))
	var selected []string
	for _, alg := range source {
		alg = strings.TrimSpace(alg)
		if !slices.Contains(supportedSigningAlgs, alg) || seen[alg] {
			continue
		}
		seen[alg] = true
		selected = append(selected, alg)
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("no supported signing algorithms in %q", advertised)
	}
	return selected, nil
}

type jwksCache struct {
	url                string
	client             *http.Client
	now                func() time.Time
	mu                 sync.Mutex
	keys               []jose.JSONWebKey
	fetchedAt          time.Time
	lastRefreshAttempt time.Time
	ttl                time.Duration
	minRefresh         time.Duration
}

func newJWKSCache(jwksURL string, client *http.Client, now func() time.Time) *jwksCache {
	return &jwksCache{
		url:        jwksURL,
		client:     client,
		now:        now,
		ttl:        jwksCacheTTL,
		minRefresh: jwksMinRefresh,
	}
}

func (c *jwksCache) get(ctx context.Context, force bool) ([]jose.JSONWebKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	hasKeys := len(c.keys) > 0
	age := now.Sub(c.fetchedAt)
	if hasKeys {
		if !force && age < c.ttl {
			return c.keys, nil
		}
		if force && !c.lastRefreshAttempt.IsZero() && now.Sub(c.lastRefreshAttempt) < c.minRefresh {
			return c.keys, nil
		}
	}
	c.lastRefreshAttempt = now
	keys, err := c.fetch(ctx)
	if err != nil {
		// On a forced refresh (e.g., unknown kid or failed signature), keep
		// using cached keys while still within TTL so bogus tokens return 401
		// instead of 500 during a transient JWKS outage.
		if force && hasKeys && age < c.ttl {
			return c.keys, nil
		}
		return nil, fmt.Errorf("%w: %v", errKeySetUnavailable, err)
	}
	c.keys = keys
	c.fetchedAt = now
	return keys, nil
}

func (c *jwksCache) fetch(ctx context.Context) ([]jose.JSONWebKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks endpoint returned status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes))
	if err != nil {
		return nil, err
	}
	var doc struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("decode jwks: %w", err)
	}
	keys := make([]jose.JSONWebKey, 0, len(doc.Keys))
	for _, raw := range doc.Keys {
		var key jose.JSONWebKey
		if err := json.Unmarshal(raw, &key); err != nil {
			continue
		}
		if !key.Valid() || !key.IsPublic() || (key.Use != "" && !strings.EqualFold(key.Use, "sig")) {
			continue
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil, errors.New("jwks contains no usable signing keys")
	}
	return keys, nil
}

type jwtVerifier struct {
	jwks *jwksCache
	now  func() time.Time
}

func (v *jwtVerifier) verify(ctx context.Context, raw string, newClaims func() jwt.Claims, allowedAlgs []string, opts ...jwt.ParserOption) (jwt.Claims, *jwt.Token, error) {
	unverified, _, err := jwt.NewParser(jwt.WithoutClaimsValidation()).ParseUnverified(raw, jwt.MapClaims{})
	if err != nil {
		return nil, nil, fmt.Errorf("malformed jwt: %w", err)
	}
	alg, _ := unverified.Header["alg"].(string)
	if alg == "" || !slices.Contains(allowedAlgs, alg) {
		return nil, nil, fmt.Errorf("unsupported signing algorithm %q", alg)
	}
	kid, _ := unverified.Header["kid"].(string)

	parserOpts := make([]jwt.ParserOption, 0, len(opts)+3)
	parserOpts = append(parserOpts,
		jwt.WithValidMethods(allowedAlgs),
		jwt.WithLeeway(jwtClockSkew),
		jwt.WithTimeFunc(v.now),
	)
	parserOpts = append(parserOpts, opts...)

	keys, err := v.jwks.get(ctx, false)
	if err != nil {
		return nil, nil, err
	}
	candidates := matchingKeys(keys, kid, alg)
	if len(candidates) > 0 {
		if claims, tok, err := verifyWithKeys(raw, candidates, newClaims, parserOpts); err == nil {
			return claims, tok, nil
		}
	}

	// Unknown kid or failed signature: refresh once (rate-limited) and retry.
	refreshed, err := v.jwks.get(ctx, true)
	if err != nil {
		return nil, nil, err
	}
	refreshedCandidates := matchingKeys(refreshed, kid, alg)
	if len(refreshedCandidates) == 0 {
		return nil, nil, fmt.Errorf("no matching signing key for kid %q", kid)
	}
	claims, tok, err := verifyWithKeys(raw, refreshedCandidates, newClaims, parserOpts)
	if err != nil {
		return nil, nil, err
	}
	return claims, tok, nil
}

func matchingKeys(keys []jose.JSONWebKey, kid, alg string) []jose.JSONWebKey {
	var out []jose.JSONWebKey
	for _, key := range keys {
		if kid != "" && key.KeyID != kid {
			continue
		}
		if key.Algorithm != "" && key.Algorithm != alg {
			continue
		}
		out = append(out, key)
	}
	return out
}

func verifyWithKeys(raw string, keys []jose.JSONWebKey, newClaims func() jwt.Claims, opts []jwt.ParserOption) (jwt.Claims, *jwt.Token, error) {
	var lastErr error
	for _, key := range keys {
		claims := newClaims()
		parser := jwt.NewParser(opts...)
		tok, err := parser.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) {
			return key.Key, nil
		})
		if err == nil && tok != nil && tok.Valid {
			return claims, tok, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no matching signing key")
	}
	return nil, nil, lastErr
}
