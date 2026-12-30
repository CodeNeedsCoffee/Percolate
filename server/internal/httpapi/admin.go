package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
)

// throttle allows a few attempts per key, for codes that could be guessed.
type throttle struct {
	mu sync.Mutex
	m  map[string][]time.Time
}

// allow is for things done rarely: ten in ten minutes.
func (t *throttle) allow(key string) bool { return t.upTo(key, 10) }

func (t *throttle) upTo(key string, most int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	cut := time.Now().Add(-10 * time.Minute)
	for k, times := range t.m {
		if len(times) == 0 || times[len(times)-1].Before(cut) {
			delete(t.m, k)
		}
	}
	recent := t.m[key][:0]
	for _, at := range t.m[key] {
		if at.After(cut) {
			recent = append(recent, at)
		}
	}
	if len(recent) >= most {
		t.m[key] = recent
		return false
	}
	t.m[key] = append(recent, time.Now())
	return true
}

func tooMany(w http.ResponseWriter) {
	writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many attempts; wait ten minutes"})
}

func unavailable(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "this server isn't set up for that"})
}

// visitor is who a request came from. Behind a tunnel or proxy on this machine or network every
// connection looks the same, so the address it passes on is used; from anywhere else that
// header could say anything and is ignored.
func visitor(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip == nil || !(ip.IsLoopback() || ip.IsPrivate()) {
		return host
	}
	if v := r.Header.Get("CF-Connecting-IP"); v != "" {
		return v
	}
	// the last entry is the one the nearest proxy added
	forwarded := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	if v := strings.TrimSpace(forwarded[len(forwarded)-1]); v != "" {
		return v
	}
	return host
}

// pair signs a child's device in with the code their guardian showed them.
func (a *api) pair(w http.ResponseWriter, r *http.Request) {
	if a.accounts == nil {
		unavailable(w)
		return
	}
	// ten tries per visitor. The codes are 128 bits long; this only limits noise.
	if !a.throttle.allow("pair:" + visitor(r)) {
		tooMany(w)
		return
	}
	var in struct{ Code string }
	if !readJSON(w, r, &in) {
		return
	}
	child, err := a.store.RedeemPairing(r.Context(), in.Code)
	if err != nil {
		writeError(w, err)
		return
	}
	token, err := a.accounts.SignInToken(r.Context(), child)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token_hash": token, "type": "magiclink"})
}

// recover removes a lost second factor using one of the recovery codes.
func (a *api) recoverFactor(w http.ResponseWriter, r *http.Request, u auth.User) {
	if a.accounts == nil {
		unavailable(w)
		return
	}
	if !a.throttle.allow("recover:" + u.ID) {
		tooMany(w)
		return
	}
	var in struct{ Code string }
	if !readJSON(w, r, &in) {
		return
	}
	// look first, so a code isn't spent when the sign-in service can't be reached
	factors, err := a.accounts.Factors(r.Context(), u.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := a.store.UseRecoveryCode(r.Context(), u.ID, in.Code); err != nil {
		writeError(w, err)
		return
	}
	if err := a.accounts.RemoveFactors(r.Context(), u.ID, factors); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "second factor removed; set it up again"})
}

// deleteAccount removes the caller's account and the child accounts they look after.
func (a *api) deleteAccount(w http.ResponseWriter, r *http.Request, u auth.User) {
	if a.accounts == nil {
		unavailable(w)
		return
	}
	var in struct{ Confirm string }
	if !readJSON(w, r, &in) {
		return
	}
	if in.Confirm != "DELETE" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `send "confirm": "DELETE" to delete this account`})
		return
	}
	ids, err := a.store.AccountsToDelete(r.Context(), u)
	if err != nil {
		writeError(w, err)
		return
	}
	for _, id := range ids {
		if err := a.accounts.Delete(r.Context(), id); err != nil {
			writeError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{"accounts_deleted": len(ids)})
}

// admin lets only admins who used a second factor through. The database decides.
func (a *api) admin(h func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
	return a.signedIn(func(w http.ResponseWriter, r *http.Request, u auth.User) {
		if err := a.store.RequireAdmin(r.Context(), u); err != nil {
			writeError(w, err)
			return
		}
		h(w, r, u)
	})
}

func (a *api) createChild(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if a.accounts == nil {
		unavailable(w)
		return
	}
	var in struct {
		Username string `json:"username"`
		Name     string `json:"display_name"`
		Guardian string `json:"guardian_id"`
		MaxAge   int    `json:"max_age"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	child, err := a.accounts.CreateChild(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	if err := a.store.AddChild(r.Context(), child, in.Username, in.Name, in.Guardian, in.MaxAge); err != nil {
		// no profile came of it, so the sign-in account goes again
		if gone := a.accounts.Delete(context.WithoutCancel(r.Context()), child); gone != nil {
			slog.Warn("could not remove the account of a child that wasn't created", "error", gone)
		}
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": child})
}

func (a *api) overview(w http.ResponseWriter, r *http.Request, u auth.User) {
	o, err := a.store.Overview(r.Context(), u)
	if err != nil {
		writeError(w, err)
		return
	}
	active, limit := a.limit.Active()
	o["streams"] = map[string]int{"active": active, "limit": limit}
	if total, free, ok := diskSpace(a.library.Name()); ok {
		o["disk"] = map[string]uint64{"total_bytes": total, "free_bytes": free}
	}
	writeJSON(w, http.StatusOK, o)
}

func (a *api) queueJob(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct{ Kind string }
	if !readJSON(w, r, &in) {
		return
	}
	if in.Kind != "scan" && in.Kind != "backup" && in.Kind != "convert" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "only scan, backup and convert can be started here"})
		return
	}
	if err := a.store.QueueJob(r.Context(), in.Kind, u.ID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
}

func (a *api) cover(w http.ResponseWriter, r *http.Request, u auth.User) {
	_, files, err := a.store.BookFiles(r.Context(), u, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		// a paper book on a shelf they can see shows its cover, though nobody but its owner has it
		files, err = a.store.PaperCover(r.Context(), u, r.PathValue("id"))
	}
	if err != nil {
		writeError(w, err)
		return
	}
	for _, f := range files {
		if f.Kind != "cover" {
			continue
		}
		file, err := a.library.Open(f.Key)
		if err != nil {
			break
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			break
		}
		mime, send := f.Mime, file
		if r.URL.Query().Get("size") == "small" {
			if small, ok := a.thumbnail(r.Context(), f.Key, file, info); ok {
				defer small.Close()
				mime, send = "image/jpeg", small
			}
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.ServeContent(w, r, "", info.ModTime(), send)
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "no cover"})
}

func (a *api) members(w http.ResponseWriter, r *http.Request, u auth.User) {
	m, err := a.store.Members(r.Context(), u.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": m})
}

func (a *api) setMember(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct {
		Upload  bool  `json:"can_upload"`
		Share   bool  `json:"can_share"`
		Invites int   `json:"invite_limit"`
		Sees    *bool `json:"sees_my_books"` // left alone when absent
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := a.store.SetPermissions(r.Context(), u, r.PathValue("id"), in.Upload, in.Share, in.Invites); err != nil {
		writeError(w, err)
		return
	}
	if in.Sees != nil {
		if err := a.store.ShareAll(r.Context(), u.ID, r.PathValue("id"), *in.Sees); err != nil {
			writeError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (a *api) createInvite(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct {
		Note string `json:"note"` // who it is for, to tell invites apart
	}
	if r.ContentLength != 0 && !readJSON(w, r, &in) {
		return
	}
	if len([]rune(in.Note)) > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "keep the note to 100 characters"})
		return
	}
	code, err := a.store.CreateNotedInvite(r.Context(), u, in.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"code": code})
}
