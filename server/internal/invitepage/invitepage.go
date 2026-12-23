// Package invitepage is the public page an invite link opens. The code sits after "#" in the
// link, so it never reaches the server: the page only shows it and hands it to the app.
package invitepage

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed static
var files embed.FS

// Register adds the page and the two files it loads.
func Register(mux *http.ServeMux) {
	static, err := fs.Sub(files, "static")
	if err != nil {
		panic(err) // the folder is built into the binary
	}
	for route, name := range map[string]string{"/invite": "invite.html", "/invite.js": "invite.js", "/invite.css": "invite.css"} {
		mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
			h.Set("Cache-Control", "no-cache")
			http.ServeFileFS(w, r, static, name)
		})
	}
}
