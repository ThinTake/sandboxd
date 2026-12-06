package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// The Svelte bundle is built by `npm run build` in web/ into dist/ (see
// web/vite.config.ts: outDir ../internal/webui/dist, base /ui/). The built
// bundle is committed to the repository so `go build ./...` works from a
// fresh checkout without Node installed.

//go:embed all:dist
var embeddedDist embed.FS

// DistFS is the embedded frontend bundle, rooted at the bundle directory
// (index.html and assets/ are at its top level).
var DistFS fs.FS

func init() {
	sub, err := fs.Sub(embeddedDist, "dist")
	if err != nil {
		panic("webui: embedded dist is unavailable: " + err.Error())
	}
	DistFS = sub
}

// StaticHandler serves the embedded Svelte bundle (used under /ui/).
//
// Static /ui/ assets are served WITHOUT authentication: the SPA shell and
// its JS/CSS hold no secrets, and every /api/v1/* route remains behind
// RequireAuth and leaks nothing to an unauthenticated visitor beyond the
// bare login form. This lets the browser load the app before the user has
// exchanged their API key for the sandboxd_session cookie.
//
// Unknown extensionless paths fall back to index.html (SPA client-side
// routes); unknown paths with a file extension are a plain 404 so missing
// assets do not silently return HTML.
func StaticHandler() http.Handler {
	fileServer := http.FileServerFS(DistFS)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/ui/")
		name = strings.TrimPrefix(name, "/")
		candidate := path.Clean("/" + name)
		candidate = strings.TrimPrefix(candidate, "/")
		if candidate == "." {
			candidate = ""
		}

		serve := func(p string) {
			// FileServerFS resolves against the FS root, so rewrite the
			// request path to the bundle-relative name.
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/" + p
			fileServer.ServeHTTP(w, r2)
		}
		// serveIndex requests a directory path (with trailing slash):
		// FileServerFS serves <dir>/index.html for it directly, whereas a
		// literal /index.html request would be canonicalised with a 301.
		serveIndex := func(dir string) {
			serve(strings.TrimSuffix(dir, "/") + "/")
		}

		if candidate == "" {
			serveIndex("")
			return
		}

		info, err := fs.Stat(DistFS, candidate)
		if err == nil && !info.IsDir() {
			serve(candidate)
			return
		}
		if err == nil && info.IsDir() {
			index := path.Join(candidate, "index.html")
			if indexInfo, indexErr := fs.Stat(DistFS, index); indexErr == nil && !indexInfo.IsDir() {
				serveIndex(candidate)
				return
			}
			// A directory without its own index falls through to the SPA
			// fallback below (it is an extensionless path).
		}

		if path.Ext(candidate) != "" {
			http.NotFound(w, r)
			return
		}
		// SPA fallback for client-side routes.
		serveIndex("")
	})
}

// RegisterStatic mounts the unauthenticated static UI on mux: GET / redirects
// to /ui/, and /ui/* serves the embedded bundle (see StaticHandler for why
// these routes are not behind RequireAuth). It must only be called when the
// web UI is enabled; when disabled neither route is mounted and both 404,
// like the /api/v1/* web UI routes.
func (a *API) RegisterStatic(mux *http.ServeMux) {
	mux.Handle("GET /ui/", StaticHandler())
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/ui/", http.StatusFound)
	})
}
