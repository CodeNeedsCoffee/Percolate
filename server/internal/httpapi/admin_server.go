package httpapi

// What the admin page needs that the database can't do for it: things that take the service
// key, and things only this process knows.

import (
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/logring"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/worker"
)

var started = time.Now()

// other returns the member an admin is acting on, who may not be the admin themselves.
func (a *api) other(w http.ResponseWriter, r *http.Request, u auth.User) (string, bool) {
	id := r.PathValue("id")
	switch {
	case a.accounts == nil:
		unavailable(w)
	case id == u.ID:
		writeJSON(w, http.StatusConflict, map[string]string{"error": "you can't do this to your own account here"})
	default:
		return id, true
	}
	return "", false
}

func (a *api) removeMember(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, ok := a.other(w, r, u)
	if !ok {
		return
	}
	ids, err := a.store.MemberAccounts(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	// logged first: afterwards there is no name left to show
	if err := a.store.Note(r.Context(), u, "member.removed", id); err != nil {
		writeError(w, err)
		return
	}
	for _, account := range ids {
		if err := a.accounts.Delete(r.Context(), account); err != nil {
			writeError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{"accounts_deleted": len(ids)})
}

func (a *api) resetFactor(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, ok := a.other(w, r, u)
	if !ok {
		return
	}
	factors, err := a.accounts.Factors(r.Context(), id)
	if err == nil {
		err = a.accounts.RemoveFactors(r.Context(), id, factors)
	}
	if err == nil {
		err = a.store.Note(r.Context(), u, "member.factor_reset", id)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"removed": len(factors)})
}

// sendSignIn emails a member their sign-in code. The admin never sees it.
func (a *api) sendSignIn(w http.ResponseWriter, r *http.Request, u auth.User) {
	if a.accounts == nil {
		unavailable(w)
		return
	}
	id := r.PathValue("id")
	if !a.throttle.allow("email:" + id) {
		tooMany(w)
		return
	}
	err := a.accounts.SendSignIn(r.Context(), id)
	if err == nil {
		err = a.store.Note(r.Context(), u, "member.sign_in_sent", id)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent"})
}

func (a *api) streams(w http.ResponseWriter, r *http.Request, _ auth.User) {
	a.applySettings()
	_, limit := a.limit.Active()
	listening, err := a.store.Listening(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"streams": a.limit.List(), "limit": limit, "listening": listening})
}

func (a *api) logs(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	writeJSON(w, http.StatusOK, map[string]any{"lines": logring.Recent()})
}

func (a *api) health(w http.ResponseWriter, r *http.Request, _ auth.User) {
	_, ffmpeg := exec.LookPath("ffmpeg")
	out := map[string]any{
		"version":        Version,
		"uptime_seconds": int(time.Since(started).Seconds()),
		"database":       a.store.Pool().Ping(r.Context()) == nil,
		"ffmpeg":         ffmpeg == nil,
		"backups":        a.backupDir != "",
	}
	if total, free, ok := diskSpace(a.library.Name()); ok {
		out["disk"] = map[string]uint64{"total_bytes": total, "free_bytes": free}
	}
	writeJSON(w, http.StatusOK, out)
}

type backupFile struct {
	Name  string    `json:"name"`
	Bytes int64     `json:"bytes"`
	At    time.Time `json:"at"`
}

// databaseBackups lists the database dumps, newest first. They are never served: a dump holds
// sign-in secrets.
func databaseBackups(dir string) ([]backupFile, error) {
	out := []backupFile{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "database-") || !strings.HasSuffix(e.Name(), ".enc") {
			continue
		}
		if info, err := e.Info(); err == nil {
			out = append(out, backupFile{e.Name(), info.Size(), info.ModTime().UTC()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

func (a *api) backups(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	if a.backupDir == "" {
		unavailable(w)
		return
	}
	list, err := databaseBackups(a.backupDir)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": list})
}

// tail keeps the last bytes written to it.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = append(t.b[:0], t.b[len(t.b)-4096:]...)
	}
	return len(p), nil
}

// checkDump decrypts a whole dump and looks for the line pg_dump writes last.
func checkDump(dir, name, key string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	var end tail
	if err := worker.Decrypt(io.Writer(&end), f, key); err != nil {
		return err
	}
	if !strings.Contains(string(end.b), "PostgreSQL database dump complete") {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// checkBackup proves the newest database backup can be read back.
func (a *api) checkBackup(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	if a.backupDir == "" {
		unavailable(w)
		return
	}
	list, err := databaseBackups(a.backupDir)
	if err == nil && len(list) == 0 {
		err = fs.ErrNotExist
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "problem": "there is no backup to check"})
		return
	}
	if err := checkDump(a.backupDir, list[0].Name, a.backupKey); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "name": list[0].Name,
			"problem": "it can't be decrypted or is cut short; check the backup key and make a new one"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": list[0].Name})
}
