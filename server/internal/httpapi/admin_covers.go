package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
)

const maxCover = 5 << 20

var coverTypes = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}

// adminCover shows any book's cover, so an admin can see a wrong one on a book they can't open.
func (a *api) adminCover(w http.ResponseWriter, r *http.Request, _ auth.User) {
	key, mime, err := a.store.Cover(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	file, err := a.library.Open(key)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no cover"})
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", info.ModTime(), file)
}

// setCover replaces a book's cover with the picture sent.
func (a *api) setCover(w http.ResponseWriter, r *http.Request, u auth.User) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCover))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "a cover can be 5 MB at most"})
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}
	a.keepCover(w, r, u, data, a.store.SetCover)
}

// keepCover stores the picture and has save make it the book's.
func (a *api) keepCover(w http.ResponseWriter, r *http.Request, u auth.User, data []byte,
	save func(ctx context.Context, u auth.User, book, key, mime string, size int) error) {
	// judged by what is in it, not by what it is called
	mime := http.DetectContentType(data)
	ext, ok := coverTypes[mime]
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "send a JPEG, PNG or WebP picture"})
		return
	}
	book := r.PathValue("id")
	key := ".covers/" + randomHex(16) + ext
	if err := errors.Join(a.library.MkdirAll(".covers", 0o750), a.library.WriteFile(key, data, 0o640)); err != nil {
		writeError(w, err)
		return
	}
	if err := save(r.Context(), u, book, key, mime, len(data)); err != nil {
		_ = a.library.Remove(key)
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}
