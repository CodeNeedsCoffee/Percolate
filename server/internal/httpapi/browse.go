package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/plugin"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/refill"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
)

// Books from elsewhere to wish for. The app asks this server, and this server asks the Refill
// server its host joined, so phones need reach only one address and Refill never learns who looks.
func (a *api) browseRoutes(mux *http.ServeMux) {
	ask := func(pattern string, path func(*http.Request) string) {
		mux.HandleFunc("GET /api/v1/browse/"+pattern, a.member(func(w http.ResponseWriter, r *http.Request, u auth.User) {
			a.browse(w, r, u, path(r))
		}))
	}
	query := func(r *http.Request, name string) string {
		return "?" + url.Values{name: {r.URL.Query().Get(name)}}.Encode()
	}
	ask("shelves", func(*http.Request) string { return "/shelves" })
	ask("shelves/{id}", func(r *http.Request) string { return "/shelves/" + url.PathEscape(r.PathValue("id")) })
	ask("search", func(r *http.Request) string { return "/search" + query(r, "q") })
	ask("by", func(r *http.Request) string { return "/by" + query(r, "author") })
	ask("books/{ref}", func(r *http.Request) string {
		return "/books/" + url.PathEscape(r.PathValue("ref")) + query(r, "quick")
	})
	mux.HandleFunc("GET /api/v1/browse/cover", a.member(a.browseCover))
}

// browsing is the approved plugin naming the Refill server, or ErrNotFound.
func (a *api) browsing(ctx context.Context) (p plugin.Plugin, err error) {
	if a.services.worker == nil {
		return p, store.ErrNotFound
	}
	list, err := a.services.worker.Approved(ctx, plugin.Browse)
	if err == nil && len(list) == 0 {
		err = store.ErrNotFound
	}
	if err != nil {
		return p, err
	}
	return list[0], nil
}

func (a *api) mayBrowse(ctx context.Context, u auth.User) bool {
	if _, err := a.browsing(ctx); err != nil {
		return false
	}
	limited, err := a.store.Limited(ctx, u.ID)
	return err == nil && !limited
}

func (a *api) browse(w http.ResponseWriter, r *http.Request, u auth.User, path string) {
	p, err := a.browsing(r.Context())
	if err == nil {
		var limited bool
		// nothing there is rated, so it can't be kept from them title by title
		if limited, err = a.store.Limited(r.Context(), u.ID); err == nil && limited {
			err = store.ErrNotAllowed
		}
	}
	if err != nil {
		writeError(w, err)
		return
	}
	if !a.throttle.upTo("browse:"+u.ID, 600) {
		tooMany(w)
		return
	}
	status, body, err := refill.Get(r.Context(), p.URL, p.Secret, path)
	if err == nil && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
		// the person did nothing wrong, and their app must not sign them out for it
		slog.Warn("Refill refused this server; is the secret the same on both?")
		status = 0
	}
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		slog.Warn("Refill couldn't be asked", "error", err)
	}
	if err != nil || status == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "the book finder couldn't be asked just now"})
		return
	}
	writeJSON(w, status, body)
}

// browseCover passes on a picture, so the shops see this server and not the reader. It asks no
// more of the plugin than wishes do: those made while it was on keep their covers.
func (a *api) browseCover(w http.ResponseWriter, r *http.Request, u auth.User) {
	address := r.URL.Query().Get("url")
	if !refill.CoverOK(address) {
		writeError(w, store.ErrNotFound)
		return
	}
	if !a.throttle.upTo("browse-covers:"+u.ID, 3000) {
		tooMany(w)
		return
	}
	data, err := refill.Cover(r.Context(), address, "Percolate/"+Version, maxCover)
	if err != nil {
		if r.Context().Err() == nil {
			slog.Warn("cover failed", "error", err)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "the cover couldn't be fetched just now"})
		}
		return
	}
	mime := http.DetectContentType(data)
	if _, ok := coverTypes[mime]; !ok {
		writeError(w, store.ErrNotFound)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=604800")
	_, _ = w.Write(data)
}
