//go:build integration

package importer

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Moving a whole server's people at once: PERCOLATE_LOAD_USERS of them, each with progress,
// bookmarks and history. Skipped unless asked for.
func TestProgressForManyUsers(t *testing.T) {
	url := os.Getenv("PERCOLATE_TEST_DATABASE")
	people, _ := strconv.Atoi(os.Getenv("PERCOLATE_LOAD_USERS"))
	if url == "" || people == 0 {
		t.Skip("set PERCOLATE_LOAD_USERS")
	}
	const shelf, started, sessions, marks = 137, 80, 120, 3
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string, args ...any) {
		if _, err := db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	number := func(q string) (n int) {
		if err := db.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	id := func(i int) string { return fmt.Sprintf("00000000-0000-0000-0004-%012d", i) }
	for i := range people + 1 {
		exec(`insert into auth.users (id) values ($1) on conflict do nothing`, id(i))
		exec(`insert into public.profiles (id, username, display_name) values ($1, $2, 'L') on conflict do nothing`,
			id(i), fmt.Sprintf("load_%05d", i))
	}
	exec(`insert into private.staff values ($1) on conflict do nothing`, id(0))
	library, openErr := os.OpenRoot(t.TempDir())
	if openErr != nil {
		t.Fatal(openErr)
	}
	src := fstest.MapFS{}
	var items []string
	for b := range shelf {
		src[fmt.Sprintf("Audio/Load/B%03d/1.mp3", b)] = file(fmt.Sprintf("load-%d", b))
		items = append(items, fmt.Sprintf(`{"id":"i%d","path":"/audiobooks/Audio/Load/B%03d"}`, b, b))
	}
	if res, err := Run(ctx, db, src, library, id(0)); err != nil || res.Added != shelf {
		t.Fatalf("%+v %v", res, err)
	}

	broken := "" // a person the old server fails on
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/api/libraries":
			fmt.Fprint(w, `{"libraries":[{"id":"l1","mediaType":"book"}]}`)
		case p == "/api/libraries/l1/items":
			fmt.Fprintf(w, `{"results":[%s]}`, strings.Join(items, ","))
		case p == "/api/libraries/l1/collections":
			fmt.Fprint(w, `{"results":[]}`)
		case p == "/api/users":
			var all []string
			for i := 1; i <= people; i++ {
				all = append(all, fmt.Sprintf(`{"id":"%d","username":"Load_%05d"}`, i, i))
			}
			// names Percolate can't have, and one nobody signed up for
			all = append(all, `{"id":"x1","username":"Jo Smith"}`, `{"id":"x2","username":"a.b@c.com"}`)
			fmt.Fprintf(w, `{"users":[%s]}`, strings.Join(all, ","))
		case broken != "" && strings.HasPrefix(p, "/api/users/"+broken):
			w.WriteHeader(http.StatusInternalServerError)
		case strings.HasSuffix(p, "/listening-sessions"):
			who := strings.Split(p, "/")[3]
			var all []string
			for s := range sessions {
				all = append(all, fmt.Sprintf(`{"id":"steeped-%s-%d","libraryItemId":"i%d","timeListening":600,"startedAt":%d}`,
					who, s, s%shelf, 1000+s))
			}
			fmt.Fprintf(w, `{"numPages":1,"sessions":[%s]}`, strings.Join(all, ","))
		default:
			var prog, bm []string
			for b := range started {
				prog = append(prog, fmt.Sprintf(`{"libraryItemId":"i%d","progress":0.5,"currentTime":300,"lastUpdate":2000}`, b))
			}
			for b := range marks {
				bm = append(bm, fmt.Sprintf(`{"libraryItemId":"i%d","title":"m","time":5}`, b))
			}
			fmt.Fprintf(w, `{"mediaProgress":[%s],"bookmarks":[%s]}`, strings.Join(prog, ","), strings.Join(bm, ","))
		}
	}))
	defer srv.Close()
	abs := ABS{URL: srv.URL, Token: "k"}
	mine := `(select id from public.profiles where username like 'load\_%')`
	rows := func() int {
		return number(`select (select count(*) from public.progress where user_id in ` + mine + `)
			+ (select count(*) from public.bookmarks where user_id in ` + mine + `)
			+ (select count(*) from public.listening_sessions where user_id in ` + mine + `)`)
	}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	from := time.Now()
	rep, err := Progress(ctx, db, library, abs, id(0), nil, nil, false)
	took := time.Since(from)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	want := people * (started + marks + sessions)
	if rep.UsersMatched != people || len(rep.UnmatchedUsers) != 2 || rep.Written != want || rows() != want {
		t.Fatalf("matched %d unmatched %v written %d rows %d want %d", rep.UsersMatched, rep.UnmatchedUsers, rep.Written, rows(), want)
	}
	if short := number(fmt.Sprintf(`select count(*) from (select user_id from public.progress where user_id in %s
		group by user_id having count(*) <> %d) x`, mine, started)); short != 0 {
		t.Fatalf("%d people without all their progress", short)
	}
	// one person the old server can't answer for doesn't hold back the rest
	exec(`delete from public.progress where user_id in ` + mine)
	broken = strconv.Itoa(people)
	part, err := Progress(ctx, db, library, abs, id(0), nil, nil, false)
	if err != nil || len(part.Failed) != 1 || part.UsersMatched != people-1 || part.Written != (people-1)*started {
		t.Fatalf("one failing: %v failed %v written %d", err, part.Failed, part.Written)
	}
	broken = ""
	if back, err := Progress(ctx, db, library, abs, id(0), nil, nil, false); err != nil || back.Written != started {
		t.Fatalf("after mending: %d %v", back.Written, err)
	}
	from = time.Now()
	again, err := Progress(ctx, db, library, abs, id(0), nil, nil, false)
	if err != nil || again.Written != 0 || rows() != want {
		t.Fatalf("second run: %d %v", again.Written, err)
	}
	t.Logf("%d people, %d rows: first run %s, second %s, %d MB allocated",
		people, want, took.Round(time.Second), time.Since(from).Round(time.Second),
		(after.TotalAlloc-before.TotalAlloc)>>20)
}
