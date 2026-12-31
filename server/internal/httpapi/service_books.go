package httpapi

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/importer"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/plugin"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/worker"
)

// A service plugin brings one book at a time: each of its files first, under a key the plugin
// chooses, then what the book is and which wishes it was brought for. Any of it can be sent again.

const keepFree = 1 << 30 // never fill the disk to its last gigabyte

var (
	bookKey     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	wishID      = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	pictureType = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".webp": true}
)

func bookFolder(from plugin.Plugin, key string) string {
	return incoming + "/books/" + from.Slug + "." + key
}

// harmless says whether a path sent by a plugin may be used below its book's folder.
func harmless(name string) bool {
	if !fs.ValidPath(name) || strings.Count(name, "/") > 8 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if len(part) > 240 || strings.HasPrefix(part, ".") || strings.ContainsFunc(part, func(r rune) bool { return unicode.IsControl(r) || r == '\\' }) {
			return false
		}
	}
	return true
}

func (a *api) sendBookFile(w http.ResponseWriter, r *http.Request, from plugin.Plugin) {
	key, name := r.PathValue("key"), r.PathValue("path")
	ext := strings.ToLower(path.Ext(name))
	if _, ok := fileTypes[ext]; !bookKey.MatchString(key) || !harmless(name) || !ok && !pictureType[ext] || r.ContentLength <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that name, file type or length can't be used"})
		return
	}
	folder := bookFolder(from, key)
	if !a.busy.take(folder) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "something else is being done with this book"})
		return
	}
	defer a.busy.release(folder)
	if _, free, ok := diskSpace(a.library.Name()); ok && uint64(r.ContentLength)+keepFree > free {
		writeError(w, store.ErrFull)
		return
	}
	to := folder + "/" + name
	if err := a.library.MkdirAll(path.Dir(to), 0o750); err != nil {
		writeError(w, err)
		return
	}
	f, err := a.library.Create(to)
	if err != nil {
		writeError(w, err)
		return
	}
	// a body that ends early is an error to read, as its length was given
	_, err = io.Copy(f, r.Body)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = a.library.Remove(to)
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"status": "received"})
}

func (a *api) takeBook(w http.ResponseWriter, r *http.Request, from plugin.Plugin) {
	var in struct {
		Title   string   `json:"title"`
		Authors []string `json:"authors"`
		Series  []string `json:"series"`
		ISBN    string   `json:"isbn"`
		Year    string   `json:"year"`
		Wishes  []string `json:"wishes"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	key := r.PathValue("key")
	fits := func(s string) bool {
		return strings.TrimSpace(s) != "" && len(s) <= 500 && !strings.Contains(s, "\x00")
	}
	ok := bookKey.MatchString(key) && fits(in.Title) && len(in.Authors) <= 20 && len(in.Series) <= 5 && len(in.Wishes) <= 100
	for _, s := range append(in.Authors, in.Series...) {
		ok = ok && fits(s)
	}
	for _, id := range in.Wishes {
		ok = ok && wishID.MatchString(id)
	}
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that book can't be used as it is described"})
		return
	}
	owner, err := a.store.BooksTo(r.Context(), from.BooksTo)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the account in books_to isn't there, or may not upload"})
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}
	folder := bookFolder(from, key)
	if !a.busy.take(folder) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "something else is being done with this book"})
		return
	}
	defer a.busy.release(folder)
	sent, err := fs.Sub(a.library.FS(), folder)
	if err != nil {
		writeError(w, err)
		return
	}
	it, err := importer.Gather(sent)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		writeError(w, err)
		return
	}
	if len(it.Audio)+len(it.Ebooks) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "send the book's files first"})
		return
	}
	it.Key = "service/" + from.Slug + "/" + key
	it.Details = importer.Details{Title: strings.TrimSpace(in.Title), Authors: in.Authors, Series: in.Series, ISBN: in.ISBN, PublishedYear: in.Year}
	audio := make([]string, len(it.Audio))
	for i, name := range it.Audio {
		audio[i] = folder + "/" + name
	}
	it.Details.Chapters = worker.Chapters(r.Context(), a.library, audio)
	books, added, err := importer.Take(r.Context(), a.store.Pool(), a.library, folder, owner, it)
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "53100" {
			err = store.ErrFull
		}
		writeError(w, err)
		return
	}
	filled := 0
	if len(in.Wishes) > 0 {
		if filled, err = a.store.FillWishes(r.Context(), in.Wishes, books); err != nil {
			writeError(w, err)
			return
		}
	}
	if err := a.library.RemoveAll(folder); err != nil {
		slog.Warn("could not clear what a service sent", "error", err) // cleared in a few days
	}
	slog.Info("a service brought a book", "service", from.Slug, "added", added, "wishes_filled", filled)
	writeJSON(w, http.StatusOK, map[string]any{"books": books, "added": added, "filled": filled})
}
