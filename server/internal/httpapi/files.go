package httpapi

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
)

const linkLife = 12 * time.Hour

type link struct {
	User    auth.User `json:"u"`
	File    string    `json:"f"`
	Expires int64     `json:"e"`
}

// links are the short-lived streaming addresses. The address itself holds who and what it is
// for, sealed with a key made from the server's settings, so it still works after a restart.
// Access is checked again on every request.
type links struct{ seal cipher.AEAD }

func newLinks(secrets ...string) links {
	sum := sha256.Sum256([]byte("percolate stream address\x00" + strings.Join(secrets, "\x00")))
	if strings.Join(secrets, "") == "" {
		sum = sha256.Sum256([]byte(randomHex(32))) // nothing lasting to make it from
	}
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		panic(err) // only a wrong key length fails, and a digest is always right
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		panic(err)
	}
	return links{seal}
}

func (l links) add(u auth.User, file string) (string, time.Time, error) {
	expires := time.Now().Add(linkLife)
	plain, err := json.Marshal(link{u, file, expires.Unix()})
	if err != nil {
		return "", expires, err
	}
	return base64.RawURLEncoding.EncodeToString(l.seal.Seal(nil, nil, plain, nil)), expires, nil
}

func (l links) get(token string) (v link, ok bool) {
	sealed, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return v, false
	}
	plain, err := l.seal.Open(nil, nil, sealed, nil)
	if err != nil || json.Unmarshal(plain, &v) != nil {
		return v, false
	}
	return v, time.Now().Unix() < v.Expires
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
	token, expires, err := a.links.add(u, f.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": "/api/v1/stream/" + token, "expires_at": expires.UTC()})
}

// stream serves file bytes. Access is checked on every request, so a loan that ends stops here.
func (a *api) stream(w http.ResponseWriter, r *http.Request) {
	l, ok := a.links.get(r.PathValue("token"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "this link has expired"})
		return
	}
	f, err := a.store.ReadableFile(r.Context(), l.User, l.File)
	if err != nil {
		writeError(w, err)
		return
	}
	a.applySettings()
	ctx, done, ok := a.limit.Start(r.Context(), l.User.ID, f.ID)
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
	http.ServeContent(&stoppable{w, ctx.Done(), func(n int) { a.limit.Sent(l.User.ID, f.ID, n) }}, r, "", info.ModTime(), file)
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
