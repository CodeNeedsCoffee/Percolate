//go:build integration

package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/convert/rartest"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/koreader"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/openlibrary"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/plugin"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/worker"
)

// the test program stands in for percolate's plugin-exec
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "plugin-exec" {
		log.Fatal(plugin.Enter(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// withServices is setup plus a background worker and the optional services.
func withServices(t *testing.T, change func(*config.Config)) (*world, *worker.Worker) {
	t.Helper()
	w := setup(t, 15)
	root, err := os.OpenRoot(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	c := config.Config{Name: "T", SupabaseURL: "https://x.supabase.co", SupabaseAnonKey: "anon", MaxStreams: 15}
	if change != nil {
		change(&c)
	}
	bg := &worker.Worker{DB: w.s.Pool(), Library: root, Plugins: worker.Plugins{Folder: c.PluginDir,
		Runner: plugin.Runner{Self: []string{os.Args[0], "plugin-exec"}}}}
	w.srv = httptest.NewServer(New(c, w.s, auth.New(c.SupabaseURL, secret), root, nil, bg))
	t.Cleanup(w.srv.Close)
	return w, bg
}

func (w *world) person(user, name string, uploads bool) {
	w.t.Helper()
	w.exec(`insert into auth.users (id) values ($1) on conflict do nothing`, user)
	w.exec(`insert into public.profiles (id, username, display_name) values ($1, $2, $2) on conflict do nothing`, user, name)
	if uploads {
		w.exec(`insert into public.member_permissions values ($1, true, true, 0) on conflict do nothing`, user)
	}
}

func (w *world) one(q string, into any, args ...any) {
	w.t.Helper()
	if err := w.s.Pool().QueryRow(context.Background(), q, args...).Scan(into); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
}

func comic(t *testing.T, salt string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range []string{"1.jpg", "2.jpg", "3.jpg", "4.jpg"} {
		f, _ := z.Create(name)
		_, _ = f.Write([]byte(salt + name))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestKOReader(t *testing.T) {
	w, bg := withServices(t, nil)
	reader := id(500)
	w.person(reader, "kor_reader", true)
	content := comic(t, "kor")
	book := w.upload(reader, "Pages.cbz", content)
	if err := bg.Once(context.Background()); err != nil { // fingerprints the file
		t.Fatal(err)
	}
	digest, _ := koreader.Digest(bytes.NewReader(content))

	made := w.json("POST", "/api/v1/koreader", reader, map[string]string{"name": "Kobo"}, 201)
	sum := md5.Sum([]byte(made["password"].(string)))
	login := map[string]string{"x-auth-user": made["username"].(string), "x-auth-key": hex.EncodeToString(sum[:])}
	ko := func(method, path string, in any, want int) map[string]any {
		t.Helper()
		body, _ := json.Marshal(in)
		code, _, data := w.call(method, "/koreader"+path, "", bytes.NewReader(body), login)
		if code != want {
			t.Fatalf("%s %s: %d %s", method, path, code, data)
		}
		out := map[string]any{}
		_ = json.Unmarshal(data, &out)
		return out
	}
	ko("GET", "/users/auth", nil, 200)
	if code, _, _ := w.call("GET", "/koreader/users/auth", "", nil, map[string]string{"x-auth-user": made["username"].(string), "x-auth-key": "wrong"}); code != 401 {
		t.Fatalf("wrong key: %d", code)
	}
	if got := ko("GET", "/syncs/progress/"+digest, nil, 200); len(got) != 0 {
		t.Fatalf("before anything: %v", got)
	}
	ko("PUT", "/syncs/progress", map[string]any{"document": digest, "progress": 2, "percentage": 0.5, "device": "Kobo", "device_id": "K1"}, 200)
	var percent float64
	w.one(`select percent::float8 from public.progress where user_id = $1 and book_id = $2 and medium = 'ebook'`, &percent, reader, book)
	if percent != 50 {
		t.Fatalf("app's place: %v", percent)
	}
	if got := ko("GET", "/syncs/progress/"+digest, nil, 200); got["progress"] != "2" || got["device"] != "Kobo" {
		t.Fatalf("own place back: %v", got)
	}
	// reading on in the app moves the e-reader
	w.exec(`update public.progress set percent = 100, recorded_at = now() + interval '5 seconds' where user_id = $1`, reader)
	if got := ko("GET", "/syncs/progress/"+digest, nil, 200); got["progress"] != "4" || got["percentage"] != 1.0 {
		t.Fatalf("the app's place: %v", got)
	}
	// a document that isn't here still syncs between e-readers
	ko("PUT", "/syncs/progress", map[string]any{"document": "elsewhere", "progress": "/body/x", "percentage": 0.1}, 200)
	if got := ko("GET", "/syncs/progress/elsewhere", nil, 200); got["progress"] != "/body/x" {
		t.Fatalf("elsewhere: %v", got)
	}
	ko("PUT", "/syncs/progress", map[string]any{"document": "x", "progress": "p", "percentage": 2}, 403)

	w.exec(`insert into private.disabled (user_id) values ($1)`, reader)
	ko("GET", "/users/auth", nil, 401)
	w.exec(`delete from private.disabled where user_id = $1`, reader)
	w.json("DELETE", "/api/v1/koreader/"+made["device_id"].(string), reader, nil, 204)
	ko("GET", "/users/auth", nil, 401)
}

func TestLookupAndDetails(t *testing.T) {
	ol := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = rw.Write([]byte(`{"docs":[{"key":"/works/OL9W","title":"Found","author_name":["An Author"]}]}`))
	}))
	defer ol.Close()
	old := openlibrary.Address
	openlibrary.Address = ol.URL
	defer func() { openlibrary.Address = old }()

	folder := t.TempDir()
	w, _ := withServices(t, func(c *config.Config) { c.PluginDir = folder })
	owner, other := id(510), id(511)
	w.person(w.admin, "admin_t", false)
	w.exec(`insert into private.staff values ($1) on conflict do nothing`, w.admin)
	w.person(owner, "look_owner", true)
	w.person(other, "look_other", false)
	book := w.upload(owner, "Untitled.cbz", comic(t, "look"))

	w.json("GET", "/api/v1/books/"+book+"/lookup", other, nil, 404)
	found := w.json("GET", "/api/v1/books/"+book+"/lookup", owner, nil, 200)["results"].([]any)
	if len(found) != 1 || found[0].(map[string]any)["title"] != "Found" {
		t.Fatalf("%v", found)
	}

	// a plugin adds results only once an admin has approved those files
	dir := filepath.Join(folder, "shelf")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := []byte("#!/bin/sh\ncat >/dev/null\necho '{\"books\":[{\"title\":\"From a plugin\"}]}'\n")
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), script, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"name":"Shelf","kind":"metadata","exec":"run.sh"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	admin := map[string]string{"Authorization": "Bearer " + tokenAt(t, w.admin, "aal2")}
	code, _, data := w.call("GET", "/api/v1/admin/plugins", "", nil, admin)
	var list struct {
		Plugins  []map[string]any
		Confined *bool
	}
	if err := json.Unmarshal(data, &list); err != nil || code != 200 || len(list.Plugins) != 1 || list.Plugins[0]["approved"] != false || list.Confined == nil {
		t.Fatalf("%d %s", code, data)
	}
	if n := len(w.json("GET", "/api/v1/books/"+book+"/lookup", owner, nil, 200)["results"].([]any)); n != 1 {
		t.Fatalf("an unapproved plugin ran: %d", n)
	}
	approve := func(digest any, want int) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"approved": true, "code_sha256": digest})
		if code, _, data := w.call("PUT", "/api/v1/admin/plugins/shelf", "", bytes.NewReader(body), admin); code != want {
			t.Fatalf("approve: %d %s", code, data)
		}
	}
	approve("something else", 404)
	approve(list.Plugins[0]["code_sha256"], 200)
	if n := len(w.json("GET", "/api/v1/books/"+book+"/lookup", owner, nil, 200)["results"].([]any)); n != 2 {
		t.Fatalf("results: %d", n)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), append(script, '\n'), 0o755); err != nil {
		t.Fatal(err)
	}
	if n := len(w.json("GET", "/api/v1/books/"+book+"/lookup", owner, nil, 200)["results"].([]any)); n != 1 {
		t.Fatalf("a changed plugin ran: %d", n)
	}

	change := map[string]any{"title": "Right Title", "isbn": "978-0-00-000000-1", "authors": []string{"An Author"}, "openlibrary_work": "OL9W"}
	w.json("PUT", "/api/v1/books/"+book+"/details", other, change, 404)
	w.json("PUT", "/api/v1/books/"+book+"/details", owner, map[string]any{"isbn": "12"}, 400)
	w.json("PUT", "/api/v1/books/"+book+"/details", owner, change, 200)
	var saved string
	w.one(`select b.title || ' / ' || b.isbn || ' / ' || p.name || ' / ' || x.value from public.books b
		join public.book_people bp on bp.book_id = b.id join public.people p on p.id = bp.person_id
		join public.work_external_ids x on x.work_id = b.work_id where b.id = $1`, &saved, book)
	if saved != "Right Title / 9780000000001 / An Author / OL9W" {
		t.Fatal(saved)
	}
}

func TestConvertOnDemand(t *testing.T) {
	w, _ := withServices(t, nil)
	owner := id(520)
	w.person(owner, "conv_owner", true)
	book := w.upload(owner, "Old.cbr", rartest.Build(rartest.File{Name: "1.jpg", Body: []byte("page")}))
	file := w.json("GET", "/api/v1/books/"+book+"/files", owner, nil, 200)["files"].([]any)[0].(map[string]any)["id"].(string)
	w.json("POST", "/api/v1/files/"+file+"/convert", owner, nil, 202)
	var mime, original string
	for range 100 {
		w.one(`select mime_type from public.media_files where id = $1`, &mime, file)
		if mime == "application/vnd.comicbook+zip" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	w.one(`select original_key from public.media_files where id = $1`, &original, file)
	if mime != "application/vnd.comicbook+zip" {
		t.Fatalf("still %s", mime)
	}
	if _, err := os.Stat(filepath.Join(w.dir, original)); err != nil {
		t.Fatal("the uploaded file is gone")
	}
	w.json("POST", "/api/v1/files/"+file+"/convert", owner, nil, 200)

	features := w.json("GET", "/api/v1/features", owner, nil, 200)
	if features["invite_page"] != true || features["push"] != false || features["kindle"].(map[string]any)["available"] != false {
		t.Fatalf("%v", features)
	}
}

func TestBrowse(t *testing.T) {
	secret, answer := strings.Repeat("s", 32), 200
	var asked string
	books := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		asked = r.URL.RequestURI()
		rw.WriteHeader(answer)
		_, _ = rw.Write([]byte(`{"books":[{"title":"Found"}]}`))
	}))
	defer books.Close()
	folder := t.TempDir()
	w, _ := withServices(t, func(c *config.Config) { c.PluginDir = folder })
	reader, child := id(530), id(531)
	w.person(w.admin, "admin_t", false)
	w.exec(`insert into private.staff values ($1) on conflict do nothing`, w.admin)
	w.person(reader, "browse_reader", false)
	w.person(child, "browse_child", false)
	w.exec(`insert into public.account_limits (user_id, guardian_id) values ($1, $2)`, child, reader)
	may := func(user string) any { return w.json("GET", "/api/v1/features", user, nil, 200)["browse"] }

	dir := filepath.Join(folder, "refill")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"Refill","kind":"browse","url":"` + books.URL + `","secret":"` + secret + `"}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	admin := map[string]string{"Authorization": "Bearer " + tokenAt(t, w.admin, "aal2")}
	_, _, data := w.call("GET", "/api/v1/admin/plugins", "", nil, admin)
	if bytes.Contains(data, []byte(secret)) {
		t.Fatal("the admin page is told the secret")
	}
	var list struct{ Plugins []map[string]any }
	if err := json.Unmarshal(data, &list); err != nil || len(list.Plugins) == 0 || list.Plugins[0]["slug"] != "refill" {
		t.Fatalf("%s", data) // listed by slug, before those of other tests
	}
	if may(reader) != false {
		t.Fatal("offered before an admin approved it")
	}
	w.json("GET", "/api/v1/browse/search?q=dune", reader, nil, 404)
	body, _ := json.Marshal(map[string]any{"approved": true, "code_sha256": list.Plugins[0]["code_sha256"]})
	if code, _, data := w.call("PUT", "/api/v1/admin/plugins/refill", "", bytes.NewReader(body), admin); code != 200 {
		t.Fatalf("approve: %d %s", code, data)
	}

	if may(reader) != true || may(child) != false {
		t.Fatal("offered to the wrong people")
	}
	w.json("GET", "/api/v1/browse/search?q=dune", child, nil, 403)
	if n := len(w.json("GET", "/api/v1/browse/search?q=a%26b&x=1", reader, nil, 200)["books"].([]any)); n != 1 || asked != "/api/v1/search?q=a%26b" {
		t.Fatal(n, asked)
	}
	w.json("GET", "/api/v1/browse/books/..%2Fpeople", reader, nil, 200)
	if asked != "/api/v1/books/..%2Fpeople?quick=" {
		t.Fatal("reached another address: " + asked)
	}
	answer = 404
	w.json("GET", "/api/v1/browse/books/OL9W", reader, nil, 404)
	answer = 401 // the servers' secrets differ, which isn't the reader's sign-in
	w.json("GET", "/api/v1/browse/shelves", reader, nil, 502)
	w.json("GET", "/api/v1/browse/cover?url=http://localhost/x", reader, nil, 404)
}
