package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/importer"
)

type importRequest struct {
	URL      string `json:"url"`
	Token    string `json:"token"`
	Me       string `json:"me"` // the admin's own name over there
	DryRun   bool   `json:"dry_run"`
	Accounts bool   `json:"create_accounts"`
}

// importDetail is what the jobs list keeps about an import. It never holds the key.
type importDetail struct {
	Source   string `json:"source"`
	URL      string `json:"url"`
	Me       string `json:"me"`
	DryRun   bool   `json:"dry_run"`
	Accounts bool   `json:"create_accounts"`

	People      int      `json:"people"`
	Matched     int      `json:"matched"`
	Places      int      `json:"places"`
	PlacesAll   int      `json:"places_all"`
	Sessions    int      `json:"sessions"`
	SessionsAll int      `json:"sessions_all"`
	Written     int      `json:"written"`
	Covers      int      `json:"covers"`
	New         []string `json:"new_accounts,omitempty"`
	Unmatched   []string `json:"unmatched,omitempty"`
	Failed      []string `json:"failed,omitempty"`
}

// importAudiobookshelf brings listening over from an Audiobookshelf server, the same way
// "percolate import-progress" does. It only reads that server. The key is used for this run
// and not kept. The work carries on after the answer; the jobs list shows how it went.
func (a *api) importAudiobookshelf(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in importRequest
	if !readJSON(w, r, &in) {
		return
	}
	bad := func(message string) { writeJSON(w, http.StatusBadRequest, map[string]string{"error": message}) }
	in.URL, in.Token, in.Me = strings.TrimSpace(in.URL), strings.TrimSpace(in.Token), strings.TrimSpace(in.Me)
	address, err := url.Parse(in.URL)
	if err != nil || address.Host == "" || address.User != nil || address.Scheme != "http" && address.Scheme != "https" {
		bad("write the Audiobookshelf address, like http://192.168.1.10:13378")
		return
	}
	if in.Token == "" || in.Me == "" {
		bad("fill in the API key and your Audiobookshelf username")
		return
	}
	var maker importer.Accounts
	if in.Accounts {
		if a.accounts == nil {
			unavailable(w)
			return
		}
		maker = a.accounts
	}
	db := a.store.Pool()
	var mine string
	if err := db.QueryRow(r.Context(), `select username from public.profiles where id = $1`, u.ID).Scan(&mine); err != nil {
		writeError(w, err)
		return
	}
	if !a.importing.CompareAndSwap(false, true) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "an import is already running"})
		return
	}
	started := false
	defer func() {
		if !started {
			a.importing.Store(false)
		}
	}()

	// check the address, the key and the name before anything is written
	abs := importer.ABS{URL: in.URL, Token: in.Token}
	names, err := abs.Usernames(r.Context())
	if err != nil {
		bad("couldn't read that Audiobookshelf: check the address, and that the key is an admin's")
		return
	}
	// otherwise their own listening would land on whoever has that name here
	if !slices.Contains(names, in.Me) {
		bad("nobody on that Audiobookshelf is called " + in.Me)
		return
	}

	detail := importDetail{Source: "audiobookshelf", URL: in.URL, Me: in.Me, DryRun: in.DryRun, Accounts: in.Accounts}
	first, err := json.Marshal(detail)
	if err != nil {
		writeError(w, err)
		return
	}
	var job string
	if err := db.QueryRow(r.Context(), `insert into public.jobs (kind, status, created_by, detail)
		values ('import', 'running', $1, $2) returning id::text`, u.ID, first).Scan(&job); err != nil {
		writeError(w, err)
		return
	}
	if !in.DryRun {
		if _, err := db.Exec(r.Context(), `insert into private.audit_log (actor, action) values ($1, 'import.audiobookshelf')`, u.ID); err != nil {
			slog.Warn("could not record the import", "error", err)
		}
	}
	started = true
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Minute)
	go func() {
		defer a.importing.Store(false)
		defer cancel()
		rep, err := importer.Progress(ctx, db, a.library, abs, u.ID, map[string]string{in.Me: mine}, maker, in.DryRun)
		if err == nil && len(rep.Failed) > 0 {
			err = errors.New("some people were not moved")
		}
		detail.People, detail.Matched = rep.Users, rep.UsersMatched
		detail.Places, detail.PlacesAll = rep.ProgressFound, rep.Progress
		detail.Sessions, detail.SessionsAll = rep.SessionsFound, rep.Sessions
		detail.Written, detail.Covers = rep.Written, rep.Covers
		detail.New, detail.Unmatched, detail.Failed = rep.NewAccounts, rep.UnmatchedUsers, rep.Failed
		status, message := "done", ""
		if err != nil {
			status, message = "failed", err.Error()
		}
		end, _ := json.Marshal(detail)
		// its own deadline: a timed-out import must still be written down
		last, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		if _, err := db.Exec(last, `update public.jobs set status = $2, error = nullif($3, ''), detail = $4, finished_at = now() where id = $1`,
			job, status, message, end); err != nil {
			slog.Error("could not record how the import went", "error", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"job": job})
}
