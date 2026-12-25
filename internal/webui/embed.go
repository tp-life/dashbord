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
	sub := FS()
	if sub == nil {
		return http.NotFoundHandler()
	}
	return handler(sub)
}

// FS returns the embedded web UI bundle (the dist directory), for workbench.BrandConfig.WebFS.
func FS() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return nil
	}
	return sub
}

func handler(sub fs.FS) http.Handler { return wbwebui.Handler(sub) }
