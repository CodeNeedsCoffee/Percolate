//go:build integration

package importer

import (
	"context"
	"os"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestImportTwice(t *testing.T) {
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
	owner := "00000000-0000-0000-0003-000000000001"
	for _, q := range []string{
		`insert into auth.users (id) values ($1) on conflict do nothing`,
		`insert into public.profiles (id, username, display_name) values ($1, 'importer_t', 'I') on conflict do nothing`,
	} {
		if _, err := db.Exec(ctx, q, owner); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, `insert into private.staff values ($1) on conflict do nothing`, owner); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	library, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	src := fstest.MapFS{
		"Audio/Ann/Saga/One/1.mp3":         file("one-audio-1"),
		"Audio/Ann/Saga/One/2.mp3":         file("one-audio-2"),
		"Audio/Ann/Saga/One/cover.jpg":     file("jpg"),
		"Audio/Ann/Saga/One/metadata.json": file(`{"title":"One","authors":["Ann"],"narrators":["Nan"],"series":["Saga #1"],"chapters":[{"title":"a","start":0,"end":60}]}`),
		"Books/Ann/One/one.epub":           file("one-epub"),
		"Books/Ann/One/metadata.json":      file(`{"title":"One","authors":["Ann"]}`),
		"Books/Ann/Empty/e.epub":           file(""),
	}
	first, err := Run(ctx, db, src, library, owner)
	if err != nil || first.Found != 3 || first.Added != 2 || len(first.Problems) != 1 {
		t.Fatalf("first run: %+v %v", first, err)
	}
	var books, works, files, chapters int
	err = db.QueryRow(ctx, `select count(distinct b.id), count(distinct b.work_id),
		(select count(*) from public.media_files m join public.books k on k.id = m.book_id where k.owner_id = $1),
		(select count(*) from public.chapters c join public.books k on k.id = c.book_id where k.owner_id = $1)
		from public.books b where b.owner_id = $1`, owner).Scan(&books, &works, &files, &chapters)
	if err != nil || books != 2 || works != 1 || files != 4 || chapters != 1 {
		t.Fatalf("books %d works %d files %d chapters %d %v", books, works, files, chapters, err)
	}
	var missing int
	rows, _ := db.Query(ctx, `select storage_key from public.media_files m join public.books k on k.id = m.book_id where k.owner_id = $1`, owner)
	for rows.Next() {
		var key string
		_ = rows.Scan(&key)
		if _, err := library.Stat(key); err != nil {
			missing++
		}
	}
	if missing != 0 {
		t.Fatalf("%d files not copied", missing)
	}
	// a new book appears before switch day
	src["Audio/Bo/Two/two.m4b"] = file("two")
	second, err := Run(ctx, db, src, library, owner)
	if err != nil || second.Added != 1 || second.Skipped != 2 {
		t.Fatalf("second run: %+v %v", second, err)
	}
}
