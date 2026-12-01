package api

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

// distFS holds the built React panel (the Vite build output of web/, kept
// in the repository so the Go binary builds without Node).
//
//go:embed all:dist
var distFS embed.FS

// spaHandler serves the embedded SPA, falling back to index.html for client
// routes (so deep links like /servers work on refresh).
func (s *Server) spaHandler() http.HandlerFunc {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("resberry: embedded dist missing: " + err.Error())
	}
	fileServer := http.FileServer(http.FS(sub))
	return func(w http.ResponseWriter, r *http.Request) {
		// API paths must never fall through to the SPA.
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, http.StatusNotFound, "not_found", "no such endpoint")
			return
		}
		if _, err := fs.Stat(sub, strings.TrimPrefix(r.URL.Path, "/")); err != nil {
			// Unknown path → serve index.html for client-side routing.
			r.URL.Path = "/"
		}
		fileServer.ServeHTTP(w, r)
	}
}
