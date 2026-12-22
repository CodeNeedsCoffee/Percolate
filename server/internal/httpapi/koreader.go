package httpapi

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/koreader"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
)

// koreaderPath is what people enter, after the server's address, as KOReader's sync server.
const koreaderPath = "/koreader"

// letters that can't be mistaken for each other on an e-reader's keyboard
const readable = "abcdefghjkmnpqrstuvwxyz23456789"

func randomWord(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	for i := range b {
		// 31 letters; dropping values past the last full round keeps them equally likely
		for b[i] >= 248 {
			if _, err := rand.Read(b[i : i+1]); err != nil {
				panic(err)
			}
		}
		b[i] = readable[int(b[i])%len(readable)]
	}
	return string(b)
}

// keyHash is what is stored for a key. KOReader sends the MD5 of the password as its key.
func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func (a *api) readerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/koreader", a.member(a.listReaders))
	mux.HandleFunc("POST /api/v1/koreader", a.member(a.addReader))
	mux.HandleFunc("DELETE /api/v1/koreader/{device}", a.member(a.removeReader))
	// KOReader's own sync protocol
	mux.HandleFunc("POST "+koreaderPath+"/users/create", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusPaymentRequired, map[string]any{"code": 2005, "message": "Make this login in the app, then choose Login here."})
	})
	mux.HandleFunc("GET "+koreaderPath+"/users/auth", a.reader(func(w http.ResponseWriter, _ *http.Request, _ auth.User, _ string) {
		writeJSON(w, http.StatusOK, map[string]string{"authorized": "OK"})
	}))
	mux.HandleFunc("PUT "+koreaderPath+"/syncs/progress", a.reader(a.putPlace))
	mux.HandleFunc("GET "+koreaderPath+"/syncs/progress/{document}", a.reader(a.getPlace))
}

// member requires a signed-in member who has passed two-factor if they set it up.
func (a *api) member(h func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
	return a.signedIn(func(w http.ResponseWriter, r *http.Request, u auth.User) {
		if err := a.store.Member(r.Context(), u); err != nil {
			writeError(w, err)
			return
		}
		h(w, r, u)
	})
}

// reader checks the two headers KOReader sends with every request.
func (a *api) reader(h func(http.ResponseWriter, *http.Request, auth.User, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, key := r.Header.Get("x-auth-user"), r.Header.Get("x-auth-key")
		if name != "" && key != "" {
			u, device, err := a.store.ReaderLogin(r.Context(), name, keyHash(key))
			if err == nil {
				// the database's sign-in rule applies to e-readers too
				err = a.store.Member(r.Context(), u)
			}
			if err == nil {
				h(w, r, u, device)
				return
			}
			if !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotAllowed) {
				writeError(w, err)
				return
			}
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{"code": 2001, "message": "Unauthorized"})
	}
}

func (a *api) listReaders(w http.ResponseWriter, r *http.Request, u auth.User) {
	readers, err := a.store.Readers(r.Context(), u.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"server_path": koreaderPath, "readers": readers})
}

func (a *api) addReader(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct{ Name string }
	if !readJSON(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "E-reader"
	}
	if len(name) > 80 {
		writeError(w, store.ErrInvalid)
		return
	}
	password := randomWord(12)
	sum := md5.Sum([]byte(password))
	reader, err := a.store.AddReader(r.Context(), u.ID, name, randomWord(4), keyHash(hex.EncodeToString(sum[:])))
	if err != nil {
		writeError(w, err)
		return
	}
	// the password is shown this once
	writeJSON(w, http.StatusCreated, map[string]any{"server_path": koreaderPath, "device_id": reader.DeviceID,
		"username": reader.Username, "password": password})
}

func (a *api) removeReader(w http.ResponseWriter, r *http.Request, u auth.User) {
	if err := a.store.RemoveReader(r.Context(), u.ID, r.PathValue("device")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) putPlace(w http.ResponseWriter, r *http.Request, u auth.User, device string) {
	// KOReader sends the position as a string for flowing books and as a number for fixed pages
	var in struct {
		Document   string  `json:"document"`
		Progress   any     `json:"progress"`
		Percentage float64 `json:"percentage"`
		Device     string  `json:"device"`
		DeviceID   string  `json:"device_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	position, ok := positionText(in.Progress)
	if !ok || in.Document == "" || len(in.Document) > 100 || len(position) > 2000 ||
		len(in.Device) > 200 || len(in.DeviceID) > 200 || !(in.Percentage >= 0 && in.Percentage <= 1) {
		writeJSON(w, http.StatusForbidden, map[string]any{"code": 2003, "message": "Invalid request"})
		return
	}
	at, err := a.store.SavePlace(r.Context(), u, device, store.Place{Document: in.Document, Progress: position,
		Percentage: in.Percentage, Device: in.Device, DeviceID: in.DeviceID})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"document": in.Document, "timestamp": at.Unix()})
}

// getPlace answers with whichever is newer: what an e-reader said, or where the app has got to.
func (a *api) getPlace(w http.ResponseWriter, r *http.Request, u auth.User, _ string) {
	document := r.PathValue("document")
	saved, err := a.store.SavedPlace(r.Context(), u.ID, document)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, err)
		return
	}
	have := err == nil
	d, err := a.store.FindDocument(r.Context(), u, document)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, err)
		return
	}
	fraction := d.Percent / 100
	// saving an e-reader's place writes the app's at the same moment, so "newer" allows a second
	if err == nil && !d.Recorded.IsZero() && (!have || d.Recorded.Sub(saved.Updated).Seconds() > 1) &&
		(!have || math.Abs(fraction-saved.Percentage) > 0.001) {
		if position, ok := a.position(d, fraction); ok {
			writeJSON(w, http.StatusOK, map[string]any{"document": document, "progress": position, "percentage": fraction,
				"device": "Percolate", "device_id": "percolate", "timestamp": d.Recorded.Unix()})
			return
		}
	}
	if !have {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"document": document, "progress": saved.Progress, "percentage": saved.Percentage,
		"device": saved.Device, "device_id": saved.DeviceID, "timestamp": saved.Updated.Unix()})
}

func (a *api) position(d store.Document, fraction float64) (string, bool) {
	f, err := a.library.Open(d.Key)
	if err != nil {
		return "", false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", false
	}
	var at io.ReaderAt = f
	return koreader.Place(at, info.Size(), d.Mime, fraction)
}

func positionText(v any) (string, bool) {
	switch p := v.(type) {
	case string:
		return p, p != ""
	case float64:
		return strconv.FormatFloat(p, 'f', -1, 64), true
	}
	return "", false
}
