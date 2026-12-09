package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// Handler serves the embedded SPA frontend with fallback to index.html.
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return http.NotFoundHandler()
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		if f, err := sub.Open(path); err == nil {
			_ = f.Close()
			setCacheHeaders(w, path)
			fileServer.ServeHTTP(w, r)
			return
		}
		// SPA fallback
		indexBytes, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			http.Error(w, "Frontend not built yet. Run `make build` or start Vite dev server.", http.StatusNotFound)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexBytes)
	})
}

// setCacheHeaders: hashed build assets never change; the page, the service worker and the manifest
// must be revalidated so a new release (and a new service worker) is picked up at once.
func setCacheHeaders(w http.ResponseWriter, path string) {
	switch {
	case strings.HasPrefix(path, "assets/"):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case path == "index.html" || path == "sw.js" || path == "manifest.webmanifest":
		w.Header().Set("Cache-Control", "no-cache")
	}
	if strings.HasSuffix(path, ".webmanifest") {
		w.Header().Set("Content-Type", "application/manifest+json")
	}
}
