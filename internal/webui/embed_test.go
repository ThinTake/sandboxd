package webui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ThinTake/sandboxd/internal/terminal"
	"github.com/ThinTake/sandboxd/internal/tools/files"
)

func newStaticMux(t *testing.T) http.Handler {
	t.Helper()
	workspace := t.TempDir()
	api, err := New(Options{
		Terminals: terminal.NewManager(terminal.Options{
			ShellBin:     "/bin/bash",
			WorkspaceDir: workspace,
		}),
		PathGuard: files.NewPathGuard(workspace, false),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	mux := http.NewServeMux()
	api.RegisterStatic(mux)
	return mux
}

func staticRequest(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func embeddedAsset(t *testing.T, suffix string) string {
	t.Helper()
	var found string
	err := fs.WalkDir(DistFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, suffix) && found == "" {
			found = p
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk DistFS: %v", err)
	}
	if found == "" {
		t.Fatalf("no embedded asset with suffix %q", suffix)
	}
	return found
}

func TestStaticIndexServedAtUI(t *testing.T) {
	handler := newStaticMux(t)

	rec := staticRequest(t, handler, "/ui/")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ui/ status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("GET /ui/ Content-Type = %q, want text/html", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `data-sveltekit-preload-data`) || !strings.Contains(body, "/ui/_app/immutable/") {
		t.Fatalf("GET /ui/ body missing SvelteKit mount or asset refs: %.200q", body)
	}

	// /ui (ServeMux clean redirect to /ui/) also lands on the index.
	rec = staticRequest(t, handler, "/ui")
	if rec.Code != http.StatusMovedPermanently && rec.Code != http.StatusTemporaryRedirect && rec.Code != http.StatusOK {
		t.Fatalf("GET /ui status = %d, want 301/307 or 200", rec.Code)
	}
	if rec.Code != http.StatusOK {
		if loc := rec.Header().Get("Location"); loc != "/ui/" {
			t.Fatalf("GET /ui Location = %q, want /ui/", loc)
		}
	}
}

func TestStaticAssetsServedWithContentTypes(t *testing.T) {
	handler := newStaticMux(t)

	js := embeddedAsset(t, ".js")
	rec := staticRequest(t, handler, "/ui/"+js)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ui/%s status = %d, want 200", js, rec.Code)
	}
	if ct := strings.ToLower(rec.Header().Get("Content-Type")); !strings.Contains(ct, "javascript") {
		t.Fatalf("JS asset Content-Type = %q, want a javascript type", ct)
	}
	if rec.Body.Len() == 0 {
		t.Fatalf("JS asset %s has an empty body", js)
	}

	css := embeddedAsset(t, ".css")
	rec = staticRequest(t, handler, "/ui/"+css)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ui/%s status = %d, want 200", css, rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/css") {
		t.Fatalf("CSS asset Content-Type = %q, want text/css", ct)
	}
	if rec.Body.Len() == 0 {
		t.Fatalf("CSS asset %s has an empty body", css)
	}
}

func TestStaticSPAFallbackAndMissingAsset(t *testing.T) {
	handler := newStaticMux(t)

	rec := staticRequest(t, handler, "/ui/some/client/route")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ui/some/client/route status = %d, want 200 (SPA fallback)", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("SPA fallback Content-Type = %q, want text/html", ct)
	}
	if !strings.Contains(rec.Body.String(), `data-sveltekit-preload-data`) {
		t.Fatalf("SPA fallback body is not index.html: %.200q", rec.Body.String())
	}

	rec = staticRequest(t, handler, "/ui/_app/immutable/does-not-exist.js")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET missing asset status = %d, want 404", rec.Code)
	}
}

func TestStaticRootRedirect(t *testing.T) {
	handler := newStaticMux(t)

	rec := staticRequest(t, handler, "/")
	if rec.Code != http.StatusFound {
		t.Fatalf("GET / status = %d, want 302", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/ui/" {
		t.Fatalf("GET / Location = %q, want /ui/", loc)
	}
}
