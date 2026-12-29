//go:build integration

package worker

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCoversFromBookFiles(t *testing.T) {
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
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	comic, err := os.ReadFile(zipped(t, "c.cbz", map[string]string{"001.png": png}).Name())
	if err != nil {
		t.Fatal(err)
	}
	_ = root.WriteFile("c.cbz", comic, 0o640)
	book := "20000000-0000-0000-0004-000000000049"
	for _, q := range []string{
		`delete from public.books where id = '` + book + `'`,
		`insert into public.books (id, title) values ('` + book + `', 'C')`,
		`insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes)
			values ('` + book + `', 'ebook', 'c.cbz', 'application/vnd.comicbook+zip', 1)`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	defer db.Exec(ctx, `delete from public.books where id = $1`, book)

	w := &Worker{DB: db, Library: root}
	for range 2 { // the second time there is nothing left to do
		if err := w.covers(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	var key string
	if err := db.QueryRow(ctx, `select count(*), min(storage_key) from public.media_files
		where book_id = $1 and kind = 'cover'`, book).Scan(&n, &key); err != nil {
		t.Fatal(err)
	}
	if got, err := root.ReadFile(key); n != 1 || err != nil || string(got) != png {
		t.Fatalf("%d covers, %q, %v", n, got, err)
	}
}
