//go:build integration

package importer

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
	// a new book appears before switch day, plus one that shares only a first track with an
	// imported book, and an exact copy of that book in another folder
	src["Audio/Bo/Two/two.m4b"] = file("two")
	src["Audio/Ann/Intro/1.mp3"] = file("one-audio-1")
	src["Audio/Ann/Intro/2.mp3"] = file("different")
	src["Audio/Ann/Copy/1.mp3"] = file("one-audio-1")
	src["Audio/Ann/Copy/2.mp3"] = file("one-audio-2")
	second, err := Run(ctx, db, src, library, owner)
	if err != nil || second.Added != 2 || second.Skipped != 3 {
		t.Fatalf("second run: %+v %v", second, err)
	}
}

func TestProgressFromAudiobookshelf(t *testing.T) {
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
	owner := "00000000-0000-0000-0003-000000000002"
	for _, q := range []string{
		`insert into auth.users (id) values ($1) on conflict do nothing`,
		`insert into public.profiles (id, username, display_name) values ($1, 'mover_t', 'M') on conflict do nothing`,
		`insert into private.staff values ($1) on conflict do nothing`,
	} {
		if _, err := db.Exec(ctx, q, owner); err != nil {
			t.Fatal(err)
		}
	}
	library, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src := fstest.MapFS{
		"Audio/Zed/Moved/1.mp3": file("moved-audio"),
		// the old server counts the folder above as the book
		"Books/Zed/Moved/The Book/m.epub": file("moved-epub"),
	}
	if res, err := Run(ctx, db, src, library, owner); err != nil || res.Added != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	answers := map[string]string{
		"/api/libraries":                `{"libraries":[{"id":"l1","mediaType":"book"}]}`,
		"/api/libraries/l1/items":       `{"results":[{"id":"a","path":"/audiobooks/Audio/Zed/Moved"},{"id":"e","path":"/audiobooks/Books/Zed/Moved"},{"id":"gone","path":"/audiobooks/x"}]}`,
		"/api/items/a/cover":            "\x89PNG\r\n\x1a\nkept apart from the folder",
		"/api/libraries/l1/collections": `{"results":[{"name":"Favourites","books":[{"id":"a"}]}]}`,
		"/api/users":                    `{"users":[{"id":"u1","username":"Old Name"},{"id":"u2","username":"stranger"}]}`,
		"/api/users/u1": `{"mediaProgress":[{"libraryItemId":"a","progress":0.5,"currentTime":30,"lastUpdate":2000},
			{"libraryItemId":"e","ebookProgress":0.25,"ebookLocation":"cfi","lastUpdate":2000},{"libraryItemId":"gone","progress":1,"lastUpdate":1}],
			"bookmarks":[{"libraryItemId":"a","title":"here","time":12}]}`,
		"/api/users/u2":                    `{"mediaProgress":[{"libraryItemId":"a","currentTime":1,"lastUpdate":9}]}`,
		"/api/users/u1/listening-sessions": `{"numPages":1,"sessions":[{"id":"11111111-1111-1111-1111-111111111111","libraryItemId":"a","timeListening":60,"startedAt":1000},{"id":"steeped-1797570320602034-0","libraryItemId":"a","timeListening":30,"startedAt":2000},{"id":"22222222-2222-2222-2222-222222222222","libraryItemId":"removed","displayTitle":"MOVED (Unabridged)","timeListening":10,"startedAt":3000},{"id":"33333333-3333-3333-3333-333333333333","libraryItemId":"removed","displayTitle":"Never Had It","timeListening":10,"startedAt":3000}]}`,
		"/api/users/u2/listening-sessions": `{"numPages":0,"sessions":[]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, answers[r.URL.Path])
	}))
	defer srv.Close()
	abs := ABS{URL: srv.URL, Token: "k"}
	if who, err := abs.Usernames(ctx); err != nil || len(who) != 2 || who[0] != "Old Name" {
		t.Fatalf("usernames: %v %v", who, err)
	}
	names := map[string]string{"Old Name": "mover_t"}
	count := func() (n int) {
		_ = db.QueryRow(ctx, `select (select count(*) from public.progress where user_id = $1)
			+ (select count(*) from public.bookmarks where user_id = $1)
			+ (select count(*) from public.listening_sessions where user_id = $1)`, owner).Scan(&n)
		return n
	}
	dry, err := Progress(ctx, db, library, abs, owner, names, nil, true)
	if err != nil || dry.ProgressFound != 3 || dry.Progress != 4 || dry.UsersMatched != 1 || len(dry.UnmatchedUsers) != 1 || count() != 0 {
		t.Fatalf("dry run: %+v %v, rows %d", dry, err, count())
	}
	real, err := Progress(ctx, db, library, abs, owner, names, nil, false)
	if err != nil || real.Written != 6 || count() != 6 || real.CollectionBooks != 1 {
		t.Fatalf("run: %+v %v, rows %d", real, err, count())
	}
	// the picture Audiobookshelf keeps apart comes too: counted in the trial, saved once
	if dry.Covers != 1 || real.Covers != 1 {
		t.Fatalf("covers: dry %d, run %d", dry.Covers, real.Covers)
	}
	var key string
	if err := db.QueryRow(ctx, `select m.storage_key from public.media_files m join public.books b on b.id = m.book_id
		where b.owner_id = $1 and m.kind = 'cover'`, owner).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if art, err := library.ReadFile(key); err != nil || !strings.HasSuffix(string(art), "apart from the folder") {
		t.Fatalf("cover %s: %q %v", key, art, err)
	}
	again, err := Progress(ctx, db, library, abs, owner, names, nil, false)
	if err != nil || again.Written != 0 || again.Covers != 0 || count() != 6 {
		t.Fatalf("second run: %+v %v", again, err)
	}
	// a place brought over as 0% is put right by running it again, at the same moment
	answers["/api/users/u1"] = `{"mediaProgress":[{"libraryItemId":"a","currentTime":30,"duration":40,"lastUpdate":2000}]}`
	if _, err := db.Exec(ctx, `update public.progress set percent = 0 where user_id = $1 and medium = 'audio'`, owner); err != nil {
		t.Fatal(err)
	}
	var percent float64
	if _, err := Progress(ctx, db, library, abs, owner, names, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `select percent from public.progress where user_id = $1 and medium = 'audio'`, owner).Scan(&percent); err != nil || percent != 75 {
		t.Fatalf("percent %v %v", percent, err)
	}
}
