package httpapi

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/openlibrary"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
)

// mayLookUp refuses accounts with limits: what Open Library has isn't rated, so it can't be kept
// from them title by title.
func (a *api) mayLookUp(w http.ResponseWriter, r *http.Request, u auth.User) bool {
	if a.services.books == nil {
		writeError(w, store.ErrNotFound)
		return false
	}
	limited, err := a.store.Limited(r.Context(), u.ID)
	if err == nil && limited {
		err = store.ErrNotAllowed
	}
	if err != nil {
		writeError(w, err)
		return false
	}
	return true
}

// lookupTitle searches for a book that isn't on this server, by title and author or by ISBN.
func (a *api) lookupTitle(w http.ResponseWriter, r *http.Request, u auth.User) {
	q := r.URL.Query()
	title, author, isbn := strings.TrimSpace(q.Get("title")), strings.TrimSpace(q.Get("author")), q.Get("isbn")
	if isbn != "" && openlibrary.ISBN(isbn) == "" || isbn == "" && title == "" || len(title) > 500 || len(author) > 200 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "send a title or an ISBN"})
		return
	}
	if !a.mayLookUp(w, r, u) {
		return
	}
	if !a.throttle.upTo("lookup:"+u.ID, 60) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many lookups; try again in a few minutes"})
		return
	}
	found, err := a.services.books.Search(r.Context(), isbn, title, author)
	if err != nil {
		slog.Warn("lookup failed", "error", err)
		writeJSON(w, http.StatusOK, map[string]any{"results": []openlibrary.Book{},
			"problems": []string{"Open Library couldn't be asked just now"}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": found, "problems": []string{}})
}

// lookupCover passes on a result's picture, so Open Library sees this server and not the reader.
func (a *api) lookupCover(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, err := strconv.ParseInt(r.PathValue("cover"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, store.ErrNotFound)
		return
	}
	data, ok := a.openLibraryCover(w, r, u, id, "M")
	if !ok {
		return
	}
	mime := http.DetectContentType(data)
	if _, ok := coverTypes[mime]; !ok {
		writeError(w, store.ErrNotFound)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(data)
}

// setPaperCover gives someone's own paper book the cover of the result they picked.
func (a *api) setPaperCover(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct {
		Cover int64 `json:"openlibrary_cover"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Cover <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "send the number of an Open Library cover"})
		return
	}
	ok, err := a.store.OwnsPaper(r.Context(), u.ID, r.PathValue("id"))
	if err == nil && !ok {
		err = store.ErrNotFound
	}
	if err != nil {
		writeError(w, err)
		return
	}
	if data, ok := a.openLibraryCover(w, r, u, in.Cover, "L"); ok {
		a.keepCover(w, r, u, data, a.store.SetPaperCover)
	}
}

func (a *api) openLibraryCover(w http.ResponseWriter, r *http.Request, u auth.User, id int64, size string) ([]byte, bool) {
	if !a.mayLookUp(w, r, u) {
		return nil, false
	}
	if !a.throttle.upTo("covers:"+u.ID, 300) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many lookups; try again in a few minutes"})
		return nil, false
	}
	data, err := a.services.books.Picture(r.Context(), id, size, maxCover)
	if err != nil {
		slog.Warn("cover lookup failed", "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Open Library couldn't be asked just now"})
		return nil, false
	}
	return data, true
}
