package httpapi

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
)

// uploads are kept under this folder until complete
const incoming = ".uploads"

var fileTypes = map[string]struct{ kind, mime string }{
	".m4b":  {"audio", "audio/mp4"},
	".mp4":  {"audio", "audio/mp4"},
	".m4a":  {"audio", "audio/mp4"},
	".mp3":  {"audio", "audio/mpeg"},
	".flac": {"audio", "audio/flac"},
	".epub": {"ebook", "application/epub+zip"},
	".pdf":  {"ebook", "application/pdf"},
	".cbz":  {"ebook", "application/vnd.comicbook+zip"},
	".cbr":  {"ebook", "application/vnd.comicbook-rar"},
}

var uploadID = regexp.MustCompile(`^[0-9a-f]{32}$`)

type upload struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Book  string `json:"book_id,omitempty"` // add to this book instead of making one
	Title string `json:"title,omitempty"`
}

// cleanName keeps a single, harmless path element.
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return -1
		}
		return r
	}, s)
	s = strings.Trim(s, " .")
	for len(s) > 150 {
		_, size := lastRune(s)
		s = s[:len(s)-size]
	}
	return s
}

func lastRune(s string) (rune, int) {
	r := []rune(s)
	last := r[len(r)-1]
	return last, len(string(last))
}

// only one request writes to an upload at a time
type busy struct {
	mu sync.Mutex
	m  map[string]bool
}

func (b *busy) take(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m[id] {
		return false
	}
	b.m[id] = true
	return true
}

func (b *busy) release(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.m, id)
}

func (a *api) startUpload(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct {
		Name  string `json:"name"`
		Size  int64  `json:"size"`
		Book  string `json:"book_id"`
		Title string `json:"title"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	name := cleanName(in.Name)
	ext := strings.ToLower(path.Ext(name))
	if _, ok := fileTypes[ext]; !ok || len(name) <= len(ext) || in.Size <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that file type isn't supported"})
		return
	}
	if in.Book != "" {
		owns, err := a.store.OwnsBook(r.Context(), u.ID, in.Book)
		if err != nil {
			writeError(w, err)
			return
		}
		if !owns {
			writeError(w, store.ErrNotFound)
			return
		}
	}
	room, err := a.store.UploadRoom(r.Context(), u)
	if err != nil {
		writeError(w, err)
		return
	}
	// what is already on its way counts too, or starting many uploads would fill the disk
	if in.Size > room-a.unfinished(u.ID) {
		writeError(w, store.ErrFull)
		return
	}
	id := randomHex(16)
	meta, _ := json.Marshal(upload{u.ID, name, in.Size, in.Book, cleanName(in.Title)})
	if err := errors.Join(a.library.MkdirAll(incoming, 0o750),
		a.library.WriteFile(incoming+"/"+id+".json", meta, 0o640),
		a.library.WriteFile(incoming+"/"+id+".part", nil, 0o640)); err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/uploads/"+id)
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "offset": 0})
}

// unfinished is the announced size of the uploads this person has open.
func (a *api) unfinished(owner string) (total int64) {
	names, _ := fs.Glob(a.library.FS(), incoming+"/*.json")
	for _, name := range names {
		var up upload
		if meta, err := a.library.ReadFile(name); err == nil && json.Unmarshal(meta, &up) == nil && up.Owner == owner {
			total += up.Size
		}
	}
	return total
}

// pending loads an upload that belongs to the caller.
func (a *api) pending(w http.ResponseWriter, id string, u auth.User) (up upload, have int64, ok bool) {
	if uploadID.MatchString(id) {
		meta, err := a.library.ReadFile(incoming + "/" + id + ".json")
		info, errPart := a.library.Stat(incoming + "/" + id + ".part")
		if err == nil && errPart == nil && json.Unmarshal(meta, &up) == nil && up.Owner == u.ID {
			return up, info.Size(), true
		}
	}
	writeError(w, store.ErrNotFound)
	return up, 0, false
}

func (a *api) uploadStatus(w http.ResponseWriter, r *http.Request, u auth.User) {
	if up, have, ok := a.pending(w, r.PathValue("id"), u); ok {
		w.Header().Set("Upload-Offset", strconv.FormatInt(have, 10))
		w.Header().Set("Upload-Length", strconv.FormatInt(up.Size, 10))
		w.WriteHeader(http.StatusOK)
	}
}

// sendPart appends bytes. When the last one arrives, the file becomes a book.
func (a *api) sendPart(w http.ResponseWriter, r *http.Request, u auth.User) {
	id := r.PathValue("id")
	if !a.busy.take(id) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "this upload is already being sent"})
		return
	}
	defer a.busy.release(id)
	up, have, ok := a.pending(w, id, u)
	if !ok {
		return
	}
	if r.Header.Get("Upload-Offset") != strconv.FormatInt(have, 10) {
		w.Header().Set("Upload-Offset", strconv.FormatInt(have, 10))
		writeJSON(w, http.StatusConflict, map[string]string{"error": "wrong position; continue from Upload-Offset"})
		return
	}
	part := incoming + "/" + id + ".part"
	f, err := a.library.OpenFile(part, osAppend, 0o640)
	if err != nil {
		writeError(w, err)
		return
	}
	// one byte more than expected tells us the file is bigger than announced
	n, copyErr := io.Copy(f, io.LimitReader(r.Body, up.Size-have+1))
	if err := f.Close(); err != nil {
		writeError(w, err)
		return
	}
	have += n
	if have > up.Size {
		a.discard(id)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "more data than announced"})
		return
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(have, 10))
	if copyErr != nil || have < up.Size {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	book, err := a.finish(r, id, up)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"book_id": book})
}

func (a *api) discard(id string) {
	_ = a.library.Remove(incoming + "/" + id + ".part")
	_ = a.library.Remove(incoming + "/" + id + ".json")
}

func (a *api) finish(r *http.Request, id string, up upload) (string, error) {
	part := incoming + "/" + id + ".part"
	sum, err := checksum(a.library.FS(), part)
	if err != nil {
		return "", err
	}
	ext := strings.ToLower(path.Ext(up.Name))
	title := up.Title
	if title == "" {
		title = strings.TrimSpace(strings.TrimSuffix(up.Name, path.Ext(up.Name)))
	}
	key, exists, err := a.store.ExistingKey(r.Context(), sum)
	if err != nil {
		return "", err
	}
	dir := ""
	if !exists { // identical content is stored once
		dir = "Unsorted/" + title + " (" + id[:8] + ")"
		key = dir + "/" + up.Name
		if err := errors.Join(a.library.MkdirAll(dir, 0o750), a.library.Rename(part, key)); err != nil {
			return "", err
		}
	}
	n := store.NewUpload{
		Owner: up.Owner, Title: title, Kind: fileTypes[ext].kind, Mime: fileTypes[ext].mime,
		Key: key, Size: up.Size, SHA256: sum,
	}
	book := up.Book
	if book == "" {
		book, err = a.store.AddBook(r.Context(), n)
	} else {
		err = a.store.AddFile(r.Context(), book, n)
	}
	if err != nil {
		// keep what was sent: the app can finish it again without sending the file twice
		if dir != "" {
			if back := a.library.Rename(key, part); back != nil {
				return "", errors.Join(err, back)
			}
			_ = a.library.Remove(dir)
		}
		return "", err
	}
	if dir != "" && up.Book == "" {
		// the book's id travels with the folder, so moving it by hand keeps the link
		meta, _ := json.MarshalIndent(map[string]any{"percolate_id": book, "title": title}, "", "  ")
		if err := a.library.WriteFile(dir+"/metadata.json", meta, 0o640); err != nil {
			slog.Warn("could not note the book's id beside it", "error", err) // the book is saved
		}
	}
	a.discard(id)
	return book, nil
}

func checksum(fsys fs.FS, name string) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
