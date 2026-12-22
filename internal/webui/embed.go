// Package webui embeds the flagship SPA build (web/dist) and serves it through the kernel's
// workbench/webui handler (pre-gzipped assets, cache headers, SPA fallback).
package webui

import (
	"embed"
	"io/fs"
	"net/http"

	wbwebui "github.com/tp-life/workbench/webui"
)

//go:embed all:dist
var distFS embed.FS

// Handler serves the embedded SPA frontend with fallback to index.html.
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return http.NotFoundHandler()
	}
	return handler(sub)
}

func handler(sub fs.FS) http.Handler { return wbwebui.Handler(sub) }
