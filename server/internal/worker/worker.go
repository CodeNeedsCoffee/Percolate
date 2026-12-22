package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path"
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

	converting sync.Mutex
}

const keepDatabaseCopies = 30

// lastNight is the latest time the nightly hour chosen on the admin page (UTC) went by.
const lastNight = `(select t - case when t > now() then interval '1 day' else interval '0' end from (
	select date_trunc('day', now() at time zone 'utc') at time zone 'utc' + make_interval(hours =>
		coalesce((select (value #>> '{}')::int from public.server_settings where key = 'nightly_hour'), 3)) as t) x)`

// Run works until the context ends.
func (w *Worker) Run(ctx context.Context) {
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

// Once does everything that is due.
func (w *Worker) Once(ctx context.Context) error {
	if _, err := w.DB.Exec(ctx, `select private.server_heartbeat()`); err != nil {
		return err
	}
	if w.BackupDir != "" {
		if _, err := w.DB.Exec(ctx, `insert into public.jobs (kind) select 'backup'
			where not exists (select 1 from public.jobs where kind = 'backup' and created_at >= `+lastNight+`)`); err != nil {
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
	return w.removeFiles(ctx)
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
			cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", "/proc/self/fd/3")
			cmd.ExtraFiles = []*os.File{src} // ffprobe reads only the file we opened inside the library
			out, err := cmd.Output()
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

// backup writes an encrypted database dump every time, and copies new or changed library files
// once a week.
func (w *Worker) backup(ctx context.Context) (map[string]any, error) {
	if w.BackupDir == "" {
		return nil, errors.New("no backup folder is set")
	}
	out, err := os.OpenRoot(w.BackupDir)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	name := "database-" + time.Now().UTC().Format("20060102-150405") + ".sql.enc"
	cmd := exec.CommandContext(ctx, "pg_dump", "--no-owner", "--schema=public", "--schema=private", "--schema=auth", w.DatabaseURL)
	dump, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("pg_dump: %w", err)
	}
	err = w.seal(out, name, dump)
	_, _ = io.Copy(io.Discard, dump)
	if waitErr := cmd.Wait(); err == nil && waitErr != nil {
		err = fmt.Errorf("pg_dump: %w", waitErr)
	}
	if err != nil {
		_ = out.Remove(name)
		return nil, err
	}
	prune(out)

	copied := 0
	last, statErr := out.Stat("books.stamp")
	if statErr != nil || time.Since(last.ModTime()) > 7*24*time.Hour {
		if copied, err = w.copyBooks(ctx, out); err != nil {
			return nil, err
		}
		if err := out.WriteFile("books.stamp", nil, 0o600); err != nil {
			return nil, err
		}
	}
	if w.Hook != "" {
		if msg, err := exec.CommandContext(ctx, w.Hook, w.BackupDir).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("the backup was made, but copying it elsewhere failed: %s", strings.TrimSpace(string(msg)))
		}
	}
	if err := w.copyElsewhere(ctx); err != nil {
		return nil, fmt.Errorf("the backup was made, but copying it elsewhere failed: %w", err)
	}
	return map[string]any{"database": name, "books_copied": copied}, nil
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

func (w *Worker) copyBooks(ctx context.Context, out *os.Root) (int, error) {
	rows, err := w.DB.Query(ctx, `select distinct storage_key, encode(sha256(convert_to(storage_key || coalesce(encode(sha256, 'hex'), size_bytes::text), 'utf8')), 'hex')
		from public.media_files`)
	if err != nil {
		return 0, err
	}
	type f struct{ key, id string }
	files, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (f, error) {
		var v f
		return v, r.Scan(&v.key, &v.id)
	})
	if err != nil {
		return 0, err
	}
	if err := out.MkdirAll("books", 0o700); err != nil {
		return 0, err
	}
	n := 0
	var index strings.Builder
	for _, file := range files {
		name := "books/" + file.id + ".enc"
		index.WriteString(file.id + "\t" + file.key + "\n")
		if _, err := out.Stat(name); err == nil {
			continue
		}
		src, err := w.Library.Open(file.key)
		if err != nil {
			continue // a scan reports missing files
		}
		err = w.seal(out, name, src)
		src.Close()
		if err != nil {
			return n, err
		}
		n++
	}
	// the index says where each copy belongs, and is encrypted too
	return n, w.seal(out, "books-index.enc", strings.NewReader(index.String()))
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
