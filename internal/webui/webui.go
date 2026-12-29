// Package webui serves the embedded single-page app built from web/.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// static/app is produced by `pnpm build` in web/; static/fallback.html is committed.
//
//go:embed all:static
var static embed.FS

// Handler serves the SPA: real files when they exist, index.html for client routes.
func Handler() http.Handler {
	app, err := fs.Sub(static, "static/app")
	if err != nil || !exists(app, "index.html") {
		return fallback()
	}
	return spa(app)
}

func spa(app fs.FS) http.Handler {
	files := http.FileServerFS(app)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" && exists(app, name) {
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			if path.Ext(name) == ".webmanifest" {
				// Go's MIME table doesn't know it; the system's may not either.
				w.Header().Set("Content-Type", "application/manifest+json")
			}
			if name == "sw.js" || path.Ext(name) == ".webmanifest" {
				// An installed app finds an update by these.
				w.Header().Set("Cache-Control", "no-cache")
			}
			files.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(name, "assets/") {
			// A page from before an update asks for its version's files, which are gone. index.html
			// in their place would fail as "'text/html' is not a valid JavaScript MIME type";
			// a 404 says what happened, and the page offers a reload (web's ErrorBoundary).
			w.Header().Set("Cache-Control", "no-cache")
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, app, "index.html")
	})
}

func fallback() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, static, "static/fallback.html")
	})
}

func exists(fsys fs.FS, name string) bool {
	info, err := fs.Stat(fsys, name)
	return err == nil && !info.IsDir()
}
