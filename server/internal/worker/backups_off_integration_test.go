//go:build integration

package worker

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Nothing backs up on its own until an admin turns backups on: not on a new server, and not
// on one that was backing up before there was a switch.
func TestBackupsStartOff(t *testing.T) {
	url := os.Getenv("PERCOLATE_TEST_DATABASE")
	if url == "" {
		t.Skip("no test database")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	must := func(q string, args ...any) {
		if _, err := db.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func(q string) (n int) {
		if err := db.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	// stand-ins for pg_dump and for the hook, which leaves a mark when it runs
	bin, ran := t.TempDir(), filepath.Join(t.TempDir(), "hook-ran")
	write := func(name, script string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write("pg_dump", "echo dump")
	write("hook", "touch '"+ran+"'")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	library, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	w := &Worker{DB: db, Library: library, BackupDir: folder, BackupKey: "a-long-enough-backup-key", Hook: filepath.Join(bin, "hook")}

	nothing := func(when string) {
		t.Helper()
		if err := w.Once(ctx); err != nil {
			t.Fatal(err)
		}
		if made, _ := fs.ReadDir(os.DirFS(folder), "."); len(made) != 0 {
			t.Fatalf("%s: something was written: %v", when, made)
		}
		if _, err := os.Stat(ran); err == nil {
			t.Fatalf("%s: the hook ran", when)
		}
		if n := count(`select count(*)::int from public.jobs where kind = 'backup' and status in ('queued', 'running', 'done')
			and created_at > now() - interval '1 minute'`); n != 0 {
			t.Fatalf("%s: %d backup jobs", when, n)
		}
	}

	// new: the migration's own value
	must(`delete from public.jobs`)
	if n := count(`select count(*)::int from public.server_settings where key = 'backups_on' and value = 'false'::jsonb`); n != 1 {
		t.Fatal("a new server doesn't have backups off")
	}
	nothing("new server")

	// upgraded: it backed up last night, has one still queued and no setting at all
	must(`delete from public.server_settings where key = 'backups_on'`)
	must(`insert into public.jobs (kind, status, created_at, finished_at) values ('backup', 'done', now() - interval '2 days', now() - interval '2 days')`)
	must(`insert into public.jobs (kind, created_at) values ('backup', now() - interval '1 hour')`)
	nothing("upgraded server")
	if n := count(`select count(*)::int from public.jobs where kind = 'backup' and error = 'cancelled'`); n != 1 {
		t.Fatal("the queued backup wasn't cancelled")
	}

	// "Back up now" is one backup here, and nothing is sent anywhere
	admin := "10000000-0000-0000-0000-0000000000b1"
	must(`insert into auth.users (id) values ($1) on conflict do nothing`, admin)
	must(`insert into public.profiles (id, username, display_name) values ($1, 'backup_clicker', 'B') on conflict do nothing`, admin)
	must(`insert into public.jobs (kind, created_by) values ('backup', $1)`, admin)
	if err := w.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if made, _ := filepath.Glob(filepath.Join(folder, "database-*.enc")); len(made) != 1 {
		t.Fatalf("a click made %d backups", len(made))
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a click with backups off ran the hook")
	}

	// turned on, the night's backup is made and handed to the hook
	must(`delete from public.jobs`)
	must(`insert into public.server_settings values ('backups_on', 'true') on conflict (key) do update set value = excluded.value`)
	defer must(`update public.server_settings set value = 'false' where key = 'backups_on'`)
	if err := w.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Fatal("turned on, no backup was made")
	}
}
