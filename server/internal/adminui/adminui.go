// Package adminui is the server's one web screen, for admins.
package adminui

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed static
var files embed.FS

// Handler serves the screen under /admin/. connect lists the other origins it may call.
func Handler(connect string) http.Handler {
	static, err := fs.Sub(files, "static")
	if err != nil {
		panic(err) // the folder is built into the binary
	}
	server := http.StripPrefix("/admin/", http.FileServerFS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; connect-src 'self' "+connect+
			"; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		h.Set("Cache-Control", "no-cache")
		server.ServeHTTP(w, r)
	})
}
