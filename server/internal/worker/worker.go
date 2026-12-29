package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/library"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/push"
)

// Worker runs queued jobs and regular upkeep.
type Worker struct {
	DB          *pgxpool.Pool
	Library     *os.Root
	DatabaseURL string
	BackupDir   string // empty turns backups off
	BackupKey   string
	// Hook is run after a backup with the backup folder as its argument. This is how other
	// storage locations are added.
	Hook string

	Mail        config.SMTP
	KindleMaxMB int
	Push        *push.Client // nil turns push off
	Plugins     Plugins
	// Listening says whether somebody is streaming now; a backup waits for them. nil is never.
	Listening func() bool

	converting sync.Mutex
}

const keepDatabaseCopies = 30

// lastNight is the latest time the nightly hour chosen on the admin page (UTC) went by.
const lastNight = `(select t - case when t > now() then interval '1 day' else interval '0' end from (
	select date_trunc('day', now() at time zone 'utc') at time zone 'utc' + make_interval(hours =>
		coalesce((select (value #>> '{}')::int from public.server_settings where key = 'nightly_hour'), 3)) as t) x)`

// Run works until the context ends.
func (w *Worker) Run(ctx context.Context) {
	// "I'm up" has its own clock: a long copy must not look like an outage
	go w.beat(ctx)
	// a restart leaves no job half running
	_, _ = w.DB.Exec(ctx, `update public.jobs set status = 'failed', error = 'the server restarted', finished_at = now() where status = 'running'`)
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if err := w.Once(ctx); err != nil && ctx.Err() == nil {
			slog.Error("background work failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (w *Worker) beat(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if _, err := w.DB.Exec(ctx, `select private.server_heartbeat()`); err != nil && ctx.Err() == nil {
			slog.Warn("could not report that the server is up", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Once does everything that is due.
func (w *Worker) Once(ctx context.Context) error {
	if _, err := w.DB.Exec(ctx, `select private.server_heartbeat()`); err != nil {
		return err
	}
	on, err := w.BackupsOn(ctx)
	if err != nil {
		return err
	}
	if !on {
		// only a backup somebody pressed the button for goes ahead
		if _, err := w.DB.Exec(ctx, `update public.jobs set status = 'failed', error = 'cancelled', finished_at = now()
			where kind = 'backup' and status = 'queued' and created_by is null`); err != nil {
			return err
		}
	}
	if w.BackupDir != "" && on {
		// one a night, and if it fails, again an hour later, three tries in all
		if _, err := w.DB.Exec(ctx, `with tonight as (select status, finished_at from public.jobs
				where kind = 'backup' and created_at >= `+lastNight+`)
			insert into public.jobs (kind) select 'backup'
			where not exists (select 1 from tonight where status <> 'failed')
			  and (select count(*) from tonight) < 3
			  and not exists (select 1 from tonight where finished_at > now() - interval '1 hour')`); err != nil {
			return err
		}
	}
	if _, err := w.DB.Exec(ctx, `insert into public.jobs (kind) select 'scan'
		where not exists (select 1 from public.jobs where kind = 'scan' and created_at >= `+lastNight+`)`); err != nil {
		return err
	}
	if err := w.upkeep(ctx); err != nil {
		return err
	}
	for {
		var id, kind string
		err := w.DB.QueryRow(ctx, `update public.jobs set status = 'running' where id = (
			select id from public.jobs where status = 'queued' order by created_at limit 1 for update skip locked)
			returning id::text, kind`).Scan(&id, &kind)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		detail, jobErr := w.job(ctx, id, kind)
		status, message := "done", ""
		if jobErr != nil {
			status, message = "failed", jobErr.Error()
		}
		raw, _ := json.Marshal(detail)
		if _, err := w.DB.Exec(ctx, `update public.jobs set status = $2, error = nullif($3, ''), detail = $4, finished_at = now() where id = $1`,
			id, status, message, raw); err != nil {
			return err
		}
	}
	if err := w.measure(ctx); err != nil {
		return err
	}
	if err := w.covers(ctx); err != nil {
		return err
	}
	return w.removeFiles(ctx)
}

// BackupsOn says whether an admin has turned backups on. Until then nothing runs them: not the
// night, the hook or a backup plugin.
func (w *Worker) BackupsOn(ctx context.Context) (on bool, err error) {
	err = w.DB.QueryRow(ctx, `select exists (select 1 from public.server_settings
		where key = 'backups_on' and value = 'true'::jsonb)`).Scan(&on)
	return on, err
}

// measure reads the length of audio files that don't have one yet, which apps need to resume
// a book made of several files. It does nothing when ffprobe isn't installed.
func (w *Worker) measure(ctx context.Context) error {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		return nil
	}
	rows, err := w.DB.Query(ctx, `select id::text, storage_key from public.media_files
		where kind = 'audio' and duration_ms is null limit 100`)
	if err != nil {
		return err
	}
	type f struct{ id, key string }
	files, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (f, error) {
		var v f
		return v, r.Scan(&v.id, &v.key)
	})
	if err != nil {
		return err
	}
	for _, file := range files {
		var ms int64 // stays 0 for unreadable files, so they aren't retried forever
		if src, err := w.Library.Open(file.key); err == nil {
			out, err := probe(ctx, src)
			src.Close()
			if seconds, perr := strconv.ParseFloat(strings.TrimSpace(string(out)), 64); err == nil && perr == nil && seconds > 0 {
				ms = int64(seconds * 1000)
			}
		}
		if _, err := w.DB.Exec(ctx, `update public.media_files set duration_ms = $2 where id = $1`, file.id, ms); err != nil {
			return err
		}
	}
	_, err = w.DB.Exec(ctx, `update public.books b set duration_ms = d.total from (
		select book_id, sum(duration_ms) total from public.media_files where kind = 'audio'
		group by book_id having bool_and(duration_ms > 0)) d where b.id = d.book_id and b.duration_ms is null`)
	return err
}

// probe runs ffprobe on a file somebody uploaded: it gets a minute, none of the server's
// settings or keys, and may open nothing but the file it was handed.
func probe(ctx context.Context, src *os.File) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file",
		"-show_entries", "format=duration", "-of", "csv=p=0", "/proc/self/fd/3")
	cmd.ExtraFiles = []*os.File{src}
	cmd.Env = []string{}
	cmd.WaitDelay = 5 * time.Second
	return cmd.Output()
}

func (w *Worker) job(ctx context.Context, id, kind string) (map[string]any, error) {
	switch kind {
	case "scan":
		rep, err := library.Scan(ctx, w.DB, w.Library.FS())
		return map[string]any{"checked": rep.Checked, "moved": rep.Moved, "missing": rep.Missing}, err
	case "backup":
		return w.backup(ctx)
	case "convert":
		return w.convertAll(ctx)
	case "import":
		return w.importWith(ctx, id)
	}
	return map[string]any{}, fmt.Errorf("this server can't run %s jobs yet", kind)
}

// removeFiles deletes files whose books are gone and that nothing else uses.
func (w *Worker) removeFiles(ctx context.Context) error {
	rows, err := w.DB.Query(ctx, `select q.storage_key from private.files_to_delete q
		where not exists (select 1 from public.media_files m where m.storage_key = q.storage_key) limit 200`)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := w.Library.Remove(key); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("could not remove a deleted file", "error", err)
			continue
		}
		// its small copy goes with it
		if err := w.Library.Remove(library.ThumbPath(key)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("could not remove a thumbnail", "error", err)
		}
		// remove folders left holding nothing but details
		dir := path.Dir(key)
		if entries, err := fs.ReadDir(w.Library.FS(), dir); err == nil && len(entries) == 1 && entries[0].Name() == "metadata.json" {
			_ = w.Library.Remove(dir + "/metadata.json")
		}
		for dir != "." && w.Library.Remove(dir) == nil {
			dir = path.Dir(dir)
		}
		if _, err := w.DB.Exec(ctx, `delete from private.files_to_delete where storage_key = $1`, key); err != nil {
			return err
		}
	}
	return nil
}

// backup writes an encrypted database dump and copies library files that have no copy yet.
func (w *Worker) backup(ctx context.Context) (map[string]any, error) {
	name, err := w.BackupDatabase(ctx)
	if err != nil {
		return nil, err
	}
	out, err := os.OpenRoot(w.BackupDir)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	copied, missing, err := w.copyBooks(ctx, out)
	detail := map[string]any{"database": name, "books_copied": copied, "books_missing": missing}
	if err != nil {
		return detail, err
	}
	// a single backup made with backups off stays on this machine
	on, err := w.BackupsOn(ctx)
	if err != nil {
		return detail, err
	}
	if on {
		if err := w.waitForQuiet(ctx); err != nil {
			return detail, err
		}
	}
	if on && w.Hook != "" {
		if msg, err := exec.CommandContext(ctx, w.Hook, w.BackupDir).CombinedOutput(); err != nil {
			return detail, fmt.Errorf("the backup was made, but copying it elsewhere failed: %s", strings.TrimSpace(string(msg)))
		}
	}
	if on {
		if err := w.copyElsewhere(ctx); err != nil {
			return detail, fmt.Errorf("the backup was made, but copying it elsewhere failed: %w", err)
		}
	}
	if missing > 0 {
		return detail, fmt.Errorf("%d files have no backup copy: they couldn't be read from the library", missing)
	}
	return detail, nil
}

// BackupDatabase writes one encrypted dump into the backup folder and returns its name.
func (w *Worker) BackupDatabase(ctx context.Context) (string, error) {
	if w.BackupDir == "" {
		return "", errors.New("no backup folder is set")
	}
	out, err := os.OpenRoot(w.BackupDir)
	if err != nil {
		return "", err
	}
	defer out.Close()
	name := "database-" + time.Now().UTC().Format("20060102-150405") + ".sql.enc"
	// the password goes in the environment: a command line can be read by others on the machine
	address, password := splitPassword(w.DatabaseURL)
	cmd := exec.CommandContext(ctx, "pg_dump", "--no-owner", "--schema=public", "--schema=private", "--schema=auth", address)
	cmd.Env = os.Environ()
	if password != "" {
		cmd.Env = append(cmd.Env, "PGPASSWORD="+password)
	}
	complaints := &tail{}
	cmd.Stderr = complaints
	dump, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("pg_dump: %w", err)
	}
	err = w.seal(out, name, dump)
	_, _ = io.Copy(io.Discard, dump)
	if waitErr := cmd.Wait(); err == nil && waitErr != nil {
		said := string(complaints.b)
		if password != "" {
			said = strings.ReplaceAll(said, password, "…")
		}
		err = fmt.Errorf("pg_dump: %s (%w)", strings.TrimSpace(strings.ReplaceAll(said, address, "the database")), waitErr)
	}
	if err != nil {
		_ = out.Remove(name)
		return "", err
	}
	prune(out)
	return name, nil
}

// splitPassword takes the password out of a postgres:// address. Anything else is left as it is.
func splitPassword(address string) (string, string) {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return address, ""
	}
	password := ""
	if u.User != nil {
		if p, ok := u.User.Password(); ok {
			password, u.User = p, url.User(u.User.Username())
		}
	}
	if q := u.Query(); q.Has("password") {
		password = q.Get("password")
		q.Del("password")
		u.RawQuery = q.Encode()
	}
	return u.String(), password
}

// tail keeps the end of what a program complained about.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 1000 {
		t.b = t.b[len(t.b)-1000:]
	}
	return len(p), nil
}

func (w *Worker) seal(out *os.Root, name string, src io.Reader) error {
	f, err := out.OpenFile(name+".part", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	err = errors.Join(Encrypt(f, src, w.BackupKey), f.Close())
	if err != nil {
		_ = out.Remove(name + ".part")
		return err
	}
	return out.Rename(name+".part", name)
}

// deletedCopiesKept is how long the copy of a file outlives the last mention of it.
const deletedCopiesKept = 30 * 24 * time.Hour

// copyBooks copies every library file that has no copy yet, and removes copies of files that
// have been gone for a month. It returns how many it copied and how many still have none.
func (w *Worker) copyBooks(ctx context.Context, out *os.Root) (copied, missing int, err error) {
	rows, err := w.DB.Query(ctx, `select distinct storage_key, encode(sha256(convert_to(storage_key || coalesce(encode(sha256, 'hex'), size_bytes::text), 'utf8')), 'hex')
		from public.media_files`)
	if err != nil {
		return 0, 0, err
	}
	type f struct{ key, id string }
	files, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (f, error) {
		var v f
		return v, r.Scan(&v.key, &v.id)
	})
	if err != nil {
		return 0, 0, err
	}
	if err := out.MkdirAll("books", 0o700); err != nil {
		return 0, 0, err
	}
	// a copy cut short by a restart is of no use, and shouldn't be carried elsewhere
	half, err := fs.Glob(out.FS(), "books/*.part")
	if err != nil {
		return 0, 0, err
	}
	for _, name := range half {
		if err := out.Remove(name); err != nil {
			return 0, 0, err
		}
	}
	// what the last index listed, so that copies of deleted files are still known for a while
	old, err := ReadIndex(out, w.BackupKey)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return 0, 0, fmt.Errorf("the list of copied books can't be read: %w", err)
	}
	index := map[string]Copy{}
	for _, file := range files {
		index[file.id] = Copy{ID: file.id, Key: file.key}
	}
	now := time.Now().UTC()
	for _, c := range old {
		if _, still := index[c.ID]; still {
			continue
		}
		if c.Gone.IsZero() {
			c.Gone = now
		}
		if now.Sub(c.Gone) > deletedCopiesKept {
			if err := out.Remove("books/" + c.ID + ".enc"); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return 0, 0, err
			}
			continue
		}
		index[c.ID] = c
	}
	// the index is written first, so that a copy made before a failure can be put back
	var list strings.Builder
	for _, id := range slices.Sorted(maps.Keys(index)) {
		c := index[id]
		list.WriteString(c.ID + "\t" + c.Key)
		if !c.Gone.IsZero() {
			list.WriteString("\t" + c.Gone.Format(time.RFC3339))
		}
		list.WriteString("\n")
	}
	if err := w.writeIndex(out, list.String()); err != nil {
		return 0, 0, err
	}
	for _, file := range files {
		name := "books/" + file.id + ".enc"
		if _, err := out.Stat(name); err == nil {
			continue
		}
		src, err := w.Library.Open(file.key)
		if err != nil {
			missing++ // a scan says which book
			continue
		}
		err = w.seal(out, name, &yielding{ctx, w, src})
		src.Close()
		if err != nil {
			return copied, missing, err
		}
		copied++
		if ctx.Err() != nil {
			return copied, missing, ctx.Err()
		}
	}
	return copied, missing, nil
}

var quietCheck = 5 * time.Second

// waitForQuiet returns once nobody is streaming.
func (w *Worker) waitForQuiet(ctx context.Context) error {
	if w.Listening == nil || !w.Listening() {
		return ctx.Err()
	}
	slog.Info("backup paused while somebody is listening")
	for w.Listening() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(quietCheck):
		}
	}
	slog.Info("backup carrying on")
	return nil
}

// yielding is a file being copied for a backup, which stops while somebody is streaming.
type yielding struct {
	ctx context.Context
	w   *Worker
	r   io.Reader
}

func (y *yielding) Read(p []byte) (int, error) {
	if err := y.w.waitForQuiet(y.ctx); err != nil {
		return 0, err
	}
	return y.r.Read(p)
}

func (w *Worker) writeIndex(out *os.Root, list string) error {
	return w.seal(out, indexName, strings.NewReader(list))
}

func prune(out *os.Root) {
	entries, err := fs.ReadDir(out.FS(), ".")
	if err != nil {
		return
	}
	var dumps []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "database-") && strings.HasSuffix(e.Name(), ".enc") {
			dumps = append(dumps, e.Name())
		}
	}
	sort.Strings(dumps)
	for len(dumps) > keepDatabaseCopies {
		_ = out.Remove(dumps[0])
		dumps = dumps[1:]
	}
}
