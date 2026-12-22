//go:build integration

package worker

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/convert/rartest"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/mail/mailtest"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/plugin"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/push"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/push/pushtest"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "plugin-exec" {
		log.Fatal(plugin.Enter(os.Args[2:]))
	}
	os.Exit(m.Run())
}

type bench struct {
	t  *testing.T
	db *pgxpool.Pool
	w  *Worker
}

func newBench(t *testing.T) *bench {
	t.Helper()
	url := os.Getenv("PERCOLATE_TEST_DATABASE")
	if url == "" {
		t.Skip("no test database")
	}
	db, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &bench{t, db, &Worker{DB: db, Library: root, KindleMaxMB: 1}}
}

func (b *bench) exec(q string, args ...any) {
	b.t.Helper()
	if _, err := b.db.Exec(context.Background(), q, args...); err != nil {
		b.t.Fatalf("%s: %v", q, err)
	}
}

func (b *bench) text(q string, args ...any) (s string) {
	b.t.Helper()
	if err := b.db.QueryRow(context.Background(), q, args...).Scan(&s); err != nil {
		b.t.Fatalf("%s: %v", q, err)
	}
	return s
}

func (b *bench) person(n int) string {
	id := fmt.Sprintf("00000000-0000-0000-0005-%012d", n)
	b.exec(`insert into auth.users (id) values ($1) on conflict do nothing`, id)
	b.exec(`insert into public.profiles (id, username, display_name) values ($1, $2, 'W') on conflict do nothing`, id, fmt.Sprintf("work_%d", n))
	b.exec(`insert into public.member_permissions values ($1, true, true, 0) on conflict do nothing`, id)
	return id
}

func (b *bench) book(owner, name, mime string, body []byte) (book, file string) {
	b.t.Helper()
	key := "T/" + name
	if err := b.w.Library.MkdirAll("T", 0o750); err != nil {
		b.t.Fatal(err)
	}
	if err := b.w.Library.WriteFile(key, body, 0o640); err != nil {
		b.t.Fatal(err)
	}
	book = b.text(`insert into public.books (owner_id, title) values ($1, $2) returning id::text`, owner, name)
	file = b.text(`insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes)
		values ($1, 'ebook', $2, $3, $4) returning id::text`, book, key, mime, len(body))
	return book, file
}

func TestSendToKindle(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	server := mailtest.New(t)
	owner, other := b.person(1), b.person(2)
	book, file := b.book(owner, "kindle.epub", "application/epub+zip", []byte("an epub"))
	queue := func(user, file string) string {
		return b.text(`insert into public.ebook_deliveries (user_id, file_id) values ($1, $2) returning id::text`, user, file)
	}
	result := func(id string) string {
		b.exec(`update public.ebook_deliveries set next_attempt_at = now() where id = $1`, id)
		if err := b.w.DeliverOnce(ctx); err != nil {
			t.Fatal(err)
		}
		return b.text(`select status || ' ' || coalesce(error, '') from public.ebook_deliveries where id = $1`, id)
	}
	b.exec(`delete from public.ebook_deliveries`)

	if got := result(queue(owner, file)); got != "failed this server has no email set up" {
		t.Fatal(got)
	}
	b.w.Mail = config.SMTP{Host: server.Host, Port: server.Port, From: "books@example.test", Name: "P"}
	if got := result(queue(owner, file)); got != "failed add your Kindle's email address first" {
		t.Fatal(got)
	}
	b.exec(`insert into public.kindle_targets values ($1, 'me@kindle.com'), ($2, 'them@kindle.com')
		on conflict (user_id) do nothing`, owner, other)
	if got := result(queue(owner, file)); got != "sent " {
		t.Fatal(got)
	}
	if m := server.Messages(); len(m) != 1 || !strings.Contains(m[0], "To: me@kindle.com") || !strings.Contains(m[0], "kindle.epub.epub") {
		t.Fatalf("%d messages", len(m))
	}
	// shared, but not for Kindle; then allowed
	b.exec(`insert into public.book_rules (book_id, person_id, allow) values ($1, $2, true)`, book, other)
	if got := result(queue(other, file)); got != "failed you can no longer send this book" {
		t.Fatal(got)
	}
	b.exec(`update public.books set kindle_allowed = true where id = $1`, book)
	if got := result(queue(other, file)); got != "sent " {
		t.Fatal(got)
	}
	// a temporary refusal is tried again, three times in all
	server.Refuse("451 later")
	id := queue(owner, file)
	for i, want := range []string{"queued", "queued", "failed"} {
		if got := result(id); !strings.HasPrefix(got, want) {
			t.Fatalf("try %d: %s", i+1, got)
		}
	}
	_, big := b.book(owner, "big.pdf", "application/pdf", make([]byte, 2<<20))
	if got := result(queue(owner, big)); !strings.Contains(got, "over 1 MB") {
		t.Fatal(got)
	}
}

func TestPushAndReleases(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	fake := pushtest.New(t)
	client, err := push.Open(fake.AccountFile)
	if err != nil {
		t.Fatal(err)
	}
	client.Base = fake.URL
	b.w.Push = client
	user := b.person(10)
	device := b.text(`insert into public.devices (user_id, name, platform) values ($1, 'p', 'android') returning id::text`, user)
	b.exec(`insert into public.push_tokens values ($1, $2, 'token-w10')`, device, user)
	old := b.text(`insert into public.devices (user_id, name, platform) values ($1, 'q', 'ios') returning id::text`, user)
	b.exec(`insert into public.push_tokens values ($1, $2, 'gone-w10')`, old, user)
	b.exec(`update public.notifications set pushed_at = now()`)

	tell := `insert into public.notifications (user_id, event, data) values ($1, $2, '{"name":"Sam","title":"Dune"}')`
	b.exec(tell, user, "friend.request") // nothing chosen yet
	if err := b.w.DeliverOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(fake.Messages()) != 0 {
		t.Fatal("pushed without being asked")
	}
	b.exec(`insert into public.preferences (user_id, notify) values ($1, '{release}') on conflict (user_id) do update set notify = '{release}'`, user)
	// a followed author's book comes out today
	author := b.text(`insert into public.people (name) values ('Followed') returning id::text`)
	b.exec(`insert into public.follows (user_id, person_id) values ($1, $2)`, user, author)
	b.exec(`insert into public.releases (source, external_id, format, title, person_id, release_date)
		values ('manual', gen_random_uuid()::text, 'ebook', 'Out Today', $1, current_date)`, author)
	b.exec(tell, user, "friend.request")
	if err := b.w.upkeep(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.w.DeliverOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := fake.Messages(); len(got) != 1 || !strings.Contains(got[0], "Out now: Out Today") {
		t.Fatalf("%v", got)
	}
	if n := b.text(`select count(*)::text from public.push_tokens where user_id = $1`, user); n != "1" {
		t.Fatalf("tokens left: %s", n)
	}
}

func TestNightlyConversionKeepsOriginalUntilDeleted(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	owner := b.person(20)
	good, file := b.book(owner, "n.cbr", cbrMime, rartest.Build(rartest.File{Name: "1.jpg", Body: []byte("x")}))
	_, broken := b.book(owner, "broken.cbr", cbrMime, []byte("not an archive at all"))
	b.exec(`delete from public.jobs`)
	b.exec(`update public.server_settings set value = '0' where key = 'nightly_hour'`)
	defer b.exec(`update public.server_settings set value = '3' where key = 'nightly_hour'`)
	if err := b.w.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if got := b.text(`select mime_type || ' ' || storage_key || ' ' || original_key from public.media_files where id = $1`, file); got != cbzMime+" T/n.cbz T/n.cbr" {
		t.Fatal(got)
	}
	if got := b.text(`select coalesce(convert_error, '') from public.media_files where id = $1`, broken); got == "" {
		t.Fatal("the broken file wasn't noted")
	}
	if got := b.text(`select status from public.jobs where kind = 'convert'`); got != "failed" {
		t.Fatal(got)
	}
	b.exec(`delete from public.books where id = $1`, good)
	if err := b.w.Once(ctx); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"T/n.cbr", "T/n.cbz"} {
		if _, err := b.w.Library.Stat(name); err == nil {
			t.Fatalf("%s was left behind", name)
		}
	}
}

func TestBackupNotifyAndImportPlugins(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	folder, out := t.TempDir(), t.TempDir()
	b.w.Plugins = Plugins{Folder: folder, Runner: plugin.Runner{Self: []string{os.Args[0], "plugin-exec"}, Unconfined: true}}
	add := func(slug, kind, script string) {
		dir := filepath.Join(folder, slug)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"name":"`+slug+`","kind":"`+kind+`","exec":"run.sh"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	add("fail-copy", "backup", "cat >/dev/null; echo no space left >&2; exit 1")
	// the importer is told the folder to fill
	add("fetch", "import", `dir=$(sed 's/.*"dir":"\([^"]*\)".*/\1/'); mkdir -p "$dir/A Writer/Fetched Book" && printf audio > "$dir/A Writer/Fetched Book/a.m4b"`)
	b.exec(`delete from public.plugins`)
	if err := b.w.Register(ctx); err != nil {
		t.Fatal(err)
	}
	b.exec(`update public.plugins set approved_at = now()`)

	b.w.BackupDir = out
	if err := b.w.copyElsewhere(ctx); err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Fatalf("got %v", err)
	}
	b.w.BackupDir = ""

	admin := b.person(30)
	b.exec(`delete from public.jobs`)
	b.exec(`insert into public.jobs (kind, created_by, detail) values ('import', $1, '{"plugin":"fetch"}')`, admin)
	if err := b.w.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if got := b.text(`select status || ' ' || coalesce(error, '') from public.jobs where kind = 'import'`); got != "done " {
		t.Fatal(got)
	}
	if n := b.text(`select count(*)::text from public.books where owner_id = $1`, admin); n != "1" {
		t.Fatalf("books: %s", n)
	}
	b.exec(`delete from public.plugins`)
}
