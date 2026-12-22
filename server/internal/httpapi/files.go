package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sync"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
)

const linkLife = 12 * time.Hour

type link struct {
	user    auth.User
	file    string
	expires time.Time
}

// links are the short-lived streaming addresses. They live in memory, so a restart ends them
// and apps simply ask again.
type links struct {
	mu sync.Mutex
	m  map[string]link
}

func (l *links) add(u auth.User, file string) (string, time.Time) {
	token := randomHex(24)
	expires := time.Now().Add(linkLife)
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, v := range l.m {
		if time.Now().After(v.expires) {
			delete(l.m, k)
		}
	}
	l.m[token] = link{u, file, expires}
	return token, expires
}

func (l *links) get(token string) (link, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	v, ok := l.m[token]
	return v, ok && time.Now().Before(v.expires)
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // no safe way to continue without randomness
	}
	return hex.EncodeToString(b)
}

func (a *api) bookFiles(w http.ResponseWriter, r *http.Request, u auth.User) {
	access, files, err := a.store.BookFiles(r.Context(), u, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"access": access, "files": files})
}

func (a *api) fileLink(w http.ResponseWriter, r *http.Request, u auth.User) {
	f, err := a.store.ReadableFile(r.Context(), u, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	token, expires := a.links.add(u, f.ID)
	writeJSON(w, http.StatusOK, map[string]any{"url": "/api/v1/stream/" + token, "expires_at": expires.UTC()})
}

// stream serves file bytes. Access is checked on every request, so a loan that ends stops here.
func (a *api) stream(w http.ResponseWriter, r *http.Request) {
	l, ok := a.links.get(r.PathValue("token"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "this link has expired"})
		return
	}
	f, err := a.store.ReadableFile(r.Context(), l.user, l.file)
	if err != nil {
		writeError(w, err)
		return
	}
	a.applySettings()
	ctx, done, ok := a.limit.Start(r.Context(), l.user.ID, f.ID)
	if !ok {
		w.Header().Set("Retry-After", "30")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the server is at its limit; try again soon or download the book"})
		return
	}
	defer done()
	file, err := a.library.Open(f.Key)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "the file is missing"})
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", f.Mime)
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(&stoppable{w, ctx.Done(), func(n int) { a.limit.Sent(l.user.ID, f.ID, n) }}, r, "", info.ModTime(), file)
}

// stoppable ends a response when the limiter takes its place away.
type stoppable struct {
	http.ResponseWriter
	stop <-chan struct{}
	sent func(int)
}

func (s *stoppable) Write(p []byte) (int, error) {
	select {
	case <-s.stop:
		return 0, http.ErrAbortHandler
	default:
		n, err := s.ResponseWriter.Write(p)
		s.sent(n)
		return n, err
	}
}
