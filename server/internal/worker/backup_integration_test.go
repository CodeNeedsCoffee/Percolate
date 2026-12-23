//go:build integration

package worker

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// New books are copied every time, and a deleted book's copy goes a month later.
func TestBookCopies(t *testing.T) {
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
	library, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	must(`delete from public.books`)
	book := "20000000-0000-0000-0005-000000000001"
	must(`insert into public.books (id, title) values ($1, 'B')`, book)
	must(`insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes) values
		($1, 'audio', 'A/one.m4b', 'audio/mp4', 3), ($1, 'ebook', 'A/lost.epub', 'application/epub+zip', 1)`, book)
	_ = library.MkdirAll("A", 0o750)
	_ = library.WriteFile("A/one.m4b", []byte("one"), 0o640)

	w := &Worker{DB: db, Library: library, BackupKey: "a-long-enough-backup-key"}
	_ = out.MkdirAll("books", 0o700)
	_ = out.WriteFile("books/cut-short.enc.part", []byte("half"), 0o600)
	copied, missing, err := w.copyBooks(ctx, out)
	if err != nil || copied != 1 || missing != 1 {
		t.Fatalf("first: %d %d %v", copied, missing, err)
	}
	if _, err := out.Stat("books/cut-short.enc.part"); err == nil {
		t.Fatal("a half-written copy is still there")
	}
	dest, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// the file that was never copied is reported, and the rest still come back
	restored, _, err := RestoreBooks(out, dest, w.BackupKey)
	if restored != 1 || err == nil {
		t.Fatalf("restore: %d %v", restored, err)
	}
	if got, _ := dest.ReadFile("A/one.m4b"); string(got) != "one" {
		t.Fatalf("restored %q", got)
	}

	must(`delete from public.books where id = $1`, book)
	if _, _, err := w.copyBooks(ctx, out); err != nil {
		t.Fatal(err)
	}
	index, err := ReadIndex(out, w.BackupKey)
	if err != nil || len(index) != 2 || index[0].Gone.IsZero() {
		t.Fatalf("a deleted file's copy is kept for now: %+v %v", index, err)
	}
	name := "books/" + index[0].ID + ".enc"
	// a month on
	old := time.Now().Add(-31 * 24 * time.Hour).UTC().Format(time.RFC3339)
	list := ""
	for _, c := range index {
		list += c.ID + "\t" + c.Key + "\t" + old + "\n"
	}
	if err := w.writeIndex(out, list); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.copyBooks(ctx, out); err != nil {
		t.Fatal(err)
	}
	index, err = ReadIndex(out, w.BackupKey)
	if err != nil || len(index) != 0 {
		t.Fatalf("after a month: %+v %v", index, err)
	}
	if _, err := out.Stat(name); err == nil {
		t.Fatal("the copy is still there")
	}
}
