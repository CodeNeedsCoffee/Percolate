//go:build integration

package worker

import (
	"context"
	"crypto/sha256"
	"io/fs"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMovedAndDeletedFiles(t *testing.T) {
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
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("worker-audio"))
	book := "20000000-0000-0000-0004-000000000001"
	must(`delete from public.books where id = $1`, book)
	must(`insert into public.books (id, title) values ($1, 'W')`, book)
	must(`insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes, sha256)
		values ($1, 'audio', 'A/Old/w.m4b', 'audio/mp4', 12, $2)`, book, sum[:])
	_ = root.MkdirAll("A/New Series/Renamed", 0o750)
	_ = root.WriteFile("A/New Series/Renamed/renamed.m4b", []byte("worker-audio"), 0o640)

	w := &Worker{DB: db, Library: root}
	must(`delete from public.jobs`)
	if err := w.Once(ctx); err != nil {
		t.Fatal(err)
	}
	var key, status string
	_ = db.QueryRow(ctx, `select storage_key from public.media_files where book_id = $1`, book).Scan(&key)
	_ = db.QueryRow(ctx, `select status from public.jobs where kind = 'scan'`).Scan(&status)
	if key != "A/New Series/Renamed/renamed.m4b" || status != "done" {
		t.Fatalf("not relinked: %q %q", key, status)
	}
	must(`delete from public.books where id = $1`, book)
	if err := w.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat(key); err == nil {
		t.Fatal("a deleted book's file was left behind")
	}
	if entries, _ := fs.ReadDir(root.FS(), "."); len(entries) != 1 && len(entries) != 0 {
		t.Fatalf("unexpected: %v", entries)
	}
}
