// Package httpapi is the server's HTTP interface, described in api/openapi.yaml.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/accounts"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/adminui"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/invitepage"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/streams"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/worker"
)

// APIVersion changes only when older apps would break.
const APIVersion = 1

// Version is set at build time.
var Version = "dev"

type api struct {
	store      *store.Store
	auth       *auth.Verifier
	library    *os.Root
	limit      *streams.Limiter
	links      links
	busy       busy
	accounts   *accounts.Admin
	throttle   throttle
	backupDir  string
	backupKey  string
	settingsMu sync.Mutex
	settingsAt time.Time
	serverName string
	services   services
	importing  atomic.Bool
}

// Players fetch ahead in pieces, so a backup waits this long after the last one.
const quietBeforeBackup = 5 * time.Minute

const osAppend = os.O_WRONLY | os.O_APPEND

// New returns the handler for every route. Without a store only the public routes exist. bg is
// the background worker, for work an app can ask for directly.
func New(c config.Config, s *store.Store, v *auth.Verifier, library *os.Root, admin *accounts.Admin, bg ...*worker.Worker) http.Handler {
	a := &api{store: s, auth: v, library: library, limit: streams.New(max(c.MaxStreams, 1)),
		links: newLinks(c.BackupKey, c.DatabaseURL), busy: busy{m: map[string]bool{}},
		accounts: admin, throttle: throttle{m: map[string][]time.Time{}},
		backupDir: c.BackupDir, backupKey: c.BackupKey}
	if len(bg) > 0 && bg[0] != nil {
		// backups wait for listeners; set before the worker is started
		bg[0].Listening = func() bool { return a.limit.IdleFor() < quietBeforeBackup }
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		if s != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			if s.Pool().Ping(ctx) != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "the database can't be reached"})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	// what an app needs before anyone signs in; all of it is safe to publish
	mux.HandleFunc("GET /api/v1/server", func(w http.ResponseWriter, _ *http.Request) {
		name := c.Name
		if chosen := a.applySettings(); chosen != "" {
			name = chosen
		}
		settings := map[string]any{
			"name":              name,
			"version":           Version,
			"api_version":       APIVersion,
			"supabase_url":      c.SupabaseURL,
			"supabase_anon_key": c.SupabaseAnonKey,
			"auth_url":          c.AuthURL,
		}
		// lets an app use the phone's own Google sign-in instead of a browser
		if c.GoogleClientID != "" {
			settings["google_client_id"] = c.GoogleClientID
		}
		writeJSON(w, http.StatusOK, settings)
	})
	invitepage.Register(mux)
	if s != nil {
		mux.HandleFunc("POST /api/v1/invites/redeem", a.signedIn(a.redeemInvite))
		mux.HandleFunc("GET /api/v1/books/{id}/files", a.signedIn(a.bookFiles))
		mux.HandleFunc("POST /api/v1/files/{id}/link", a.signedIn(a.fileLink))
		mux.HandleFunc("GET /api/v1/stream/{token}", a.stream)
		mux.HandleFunc("POST /api/v1/uploads", a.signedIn(a.startUpload))
		mux.HandleFunc("HEAD /api/v1/uploads/{id}", a.signedIn(a.uploadStatus))
		mux.HandleFunc("PATCH /api/v1/uploads/{id}", a.signedIn(a.sendPart))
		mux.HandleFunc("GET /api/v1/books/{id}/cover", a.signedIn(a.cover))
		mux.HandleFunc("POST /api/v1/pair", a.pair)
		mux.HandleFunc("DELETE /api/v1/account", a.signedIn(a.deleteAccount))
		mux.HandleFunc("POST /api/v1/recover", a.signedIn(a.recoverFactor))
		mux.HandleFunc("GET /api/v1/admin/overview", a.admin(a.overview))
		mux.HandleFunc("POST /api/v1/admin/jobs", a.admin(a.queueJob))
		mux.HandleFunc("POST /api/v1/admin/import/audiobookshelf", a.admin(a.importAudiobookshelf))
		mux.HandleFunc("POST /api/v1/admin/children", a.admin(a.createChild))
		mux.HandleFunc("GET /api/v1/admin/members", a.admin(a.members))
		mux.HandleFunc("PUT /api/v1/admin/members/{id}", a.admin(a.setMember))
		mux.HandleFunc("POST /api/v1/admin/invites", a.admin(a.createInvite))
		mux.HandleFunc("DELETE /api/v1/admin/members/{id}", a.admin(a.removeMember))
		mux.HandleFunc("POST /api/v1/admin/members/{id}/reset-factor", a.admin(a.resetFactor))
		mux.HandleFunc("POST /api/v1/admin/members/{id}/sign-in-email", a.admin(a.sendSignIn))
		mux.HandleFunc("GET /api/v1/admin/streams", a.admin(a.streams))
		mux.HandleFunc("GET /api/v1/admin/books/{id}/cover", a.admin(a.adminCover))
		mux.HandleFunc("PUT /api/v1/admin/books/{id}/cover", a.admin(a.setCover))
		mux.HandleFunc("GET /api/v1/admin/logs", a.admin(a.logs))
		mux.HandleFunc("GET /api/v1/admin/health", a.admin(a.health))
		mux.HandleFunc("GET /api/v1/admin/backups", a.admin(a.backups))
		mux.HandleFunc("POST /api/v1/admin/backups/check", a.admin(a.checkBackup))
		mux.Handle("GET /admin/", adminui.Handler(origin(c.AuthURL)+" "+origin(c.SupabaseURL)))
		var w *worker.Worker
		if len(bg) > 0 {
			w = bg[0]
		}
		a.serviceRoutes(mux, c, w)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	})
	return headers(mux)
}

// applySettings takes up the stream limit and server name from the admin page, asking the
// database at most twice a minute. It returns the name, or "" for the configured one.
func (a *api) applySettings() string {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	if a.store != nil && time.Since(a.settingsAt) > 30*time.Second {
		a.settingsAt = time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if streams, name, err := a.store.Settings(ctx); err == nil {
			a.serverName = name
			if streams > 0 {
				a.limit.SetMax(streams)
			}
		}
	}
	return a.serverName
}

// origin is the scheme and host of an address, for the admin screen's content policy.
func origin(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// signedIn requires a valid sign-in token. What the user may do is the database's decision.
func (a *api) signedIn(h func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if ok {
			if u, err := a.auth.Verify(r.Context(), token); err == nil {
				u.AdminPage = r.Header.Get("X-Percolate-Page") == "admin"
				h(w, r, u)
				return
			}
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in again"})
	}
}

func (a *api) redeemInvite(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct {
		Code     string `json:"code"`
		Username string `json:"username"`
		Name     string `json:"display_name"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	inviter, err := a.store.Join(r.Context(), u.ID, in.Code, in.Username, in.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"invited_by": inviter})
}

func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(into); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that request couldn't be read"})
		return false
	}
	return true
}

// writeError says what went wrong without leaking server details.
func writeError(w http.ResponseWriter, err error) {
	status, message := http.StatusInternalServerError, "something went wrong on the server"
	switch {
	case errors.Is(err, accounts.ErrNoEmail):
		status, message = http.StatusConflict, "this account has no email address"
	case errors.Is(err, store.ErrNotFound):
		status, message = http.StatusNotFound, "not found"
	case errors.Is(err, store.ErrNotAllowed):
		status, message = http.StatusForbidden, "you're not allowed to do that"
	case errors.Is(err, store.ErrFull):
		status, message = http.StatusInsufficientStorage, "not enough storage left"
	case errors.Is(err, store.ErrLastAdmin):
		status, message = http.StatusConflict, "make someone else an admin first"
	case errors.Is(err, store.ErrTaken):
		status, message = http.StatusConflict, "that name is taken"
	case errors.Is(err, store.ErrInvalid):
		status, message = http.StatusBadRequest, "that name can't be used"
	default:
		slog.Error("request failed", "error", err)
	}
	writeJSON(w, status, map[string]string{"error": message})
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
