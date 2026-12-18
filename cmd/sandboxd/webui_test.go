package main

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ThinTake/sandboxd/internal/webui"
)

func TestWebUIRoutesAbsentWhenDisabled(t *testing.T) {
	cfg := testConfig()
	cfg.Tools.WebUI.Enabled = false
	handler, err := newRouter(cfg)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}

	requests := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/terminals"},
		{http.MethodPost, "/api/v1/terminals"},
		{http.MethodGet, "/api/v1/terminals/abc/ws"},
		{http.MethodGet, "/api/v1/files"},
		{http.MethodGet, "/api/v1/files/content?path=x"},
		// Phase 5: the static UI is absent too when the web UI is disabled.
		{http.MethodGet, "/ui/"},
		{http.MethodGet, "/ui/assets/index.js"},
		{http.MethodGet, "/"},
	}
	for _, tt := range requests {
		req := httptest.NewRequest(tt.method, tt.path, nil)
		req.Header.Set("Authorization", "Bearer "+testAPIKey)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s with web UI disabled status = %d, want 404", tt.method, tt.path, rec.Code)
		}
	}
}

func TestWebUIRoutesRequireAuthWhenEnabled(t *testing.T) {
	cfg := testConfig()
	cfg.Tools.WebUI.Enabled = true
	handler, err := newRouter(cfg)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}

	for _, path := range []string{"/api/v1/terminals", "/api/v1/files"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without auth status = %d, want 401", path, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/terminals", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("GET /api/v1/terminals with auth status = %d, want 200", rec.Code)
	}
}

// Query-string API keys are accepted only by /mcp; the REST routes must keep
// ignoring them and require a header or session cookie.
func TestWebUIRoutesIgnoreQueryAPIKey(t *testing.T) {
	cfg := testConfig()
	cfg.Tools.WebUI.Enabled = true
	handler, err := newRouter(cfg)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}

	for _, path := range []string{"/api/v1/terminals", "/api/v1/files"} {
		req := httptest.NewRequest(http.MethodGet, path+"?api_key="+testAPIKey, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s?api_key=<valid> without header/cookie status = %d, want 401", path, rec.Code)
		}
	}
}

// Phase 5: with the web UI enabled the embedded bundle is served at /ui/
// without authentication (the SPA shell holds no secrets), / redirects to
// /ui/, and the API routes mounted alongside it still require auth.
func TestStaticUIWhenEnabled(t *testing.T) {
	cfg := testConfig()
	cfg.Tools.WebUI.Enabled = true
	handler, err := newRouter(cfg)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}

	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}

	if rec := get("/"); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/ui/" {
		t.Fatalf("GET / status = %d Location = %q, want 302 to /ui/", rec.Code, rec.Header().Get("Location"))
	}

	rec := get("/ui/")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ui/ status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("GET /ui/ Content-Type = %q, want text/html", ct)
	}
	if body := rec.Body.String(); !strings.Contains(body, `data-sveltekit-preload-data`) || !strings.Contains(body, "/ui/_app/immutable/") {
		t.Fatalf("GET /ui/ body missing SvelteKit mount or asset refs: %.200q", body)
	}

	// A real JS asset from the bundle serves with a javascript content type.
	var jsAsset string
	_ = fs.WalkDir(webui.DistFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".js") && jsAsset == "" {
			jsAsset = p
		}
		return nil
	})
	if jsAsset == "" {
		t.Fatal("embedded bundle has no .js asset")
	}
	rec = get("/ui/" + jsAsset)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ui/%s status = %d, want 200", jsAsset, rec.Code)
	}
	if ct := strings.ToLower(rec.Header().Get("Content-Type")); !strings.Contains(ct, "javascript") {
		t.Fatalf("GET /ui/%s Content-Type = %q, want a javascript type", jsAsset, ct)
	}

	// SPA fallback for an unknown client-side route.
	rec = get("/ui/some/client/route")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `data-sveltekit-preload-data`) {
		t.Fatalf("GET /ui/some/client/route status = %d, want 200 index.html", rec.Code)
	}

	// The API next to the static UI still requires authentication.
	if rec := get("/api/v1/terminals"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/terminals without auth status = %d, want 401", rec.Code)
	}
	if rec := get("/api/v1/files"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/files without auth status = %d, want 401", rec.Code)
	}
}
