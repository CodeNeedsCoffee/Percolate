//go:build integration

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
)

const secret = "integration-secret"

type world struct {
	t     *testing.T
	s     *store.Store
	srv   *httptest.Server
	dir   string
	admin string
}

func id(n int) string { return fmt.Sprintf("00000000-0000-0000-0002-%012d", n) }

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.s.Pool().Exec(context.Background(), q, args...); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
}

func token(t *testing.T, user string) string {
	t.Helper()
	return tokenAt(t, user, "aal1")
}

func tokenAt(t *testing.T, user, level string) string {
	t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": "https://x.supabase.co/auth/v1", "aud": "authenticated", "role": "authenticated",
		"sub": user, "aal": level, "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// call makes one request and returns the status, headers and body.
func (w *world) call(method, path, user string, body io.Reader, header map[string]string) (int, http.Header, []byte) {
	w.t.Helper()
	req, err := http.NewRequest(method, w.srv.URL+path, body)
	if err != nil {
		w.t.Fatal(err)
	}
	if user != "" {
		req.Header.Set("Authorization", "Bearer "+token(w.t, user))
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		w.t.Fatal(err)
	}
	return res.StatusCode, res.Header, data
}

func (w *world) json(method, path, user string, in any, want int) map[string]any {
	w.t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	code, _, data := w.call(method, path, user, body, nil)
	if code != want {
		w.t.Fatalf("%s %s: got %d, want %d: %s", method, path, code, want, data)
	}
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	return out
}

// upload sends a file in two parts and returns the new book.
func (w *world) upload(user, name string, content []byte) string {
	w.t.Helper()
	started := w.json("POST", "/api/v1/uploads", user, map[string]any{"name": name, "size": len(content)}, 201)
	path := "/api/v1/uploads/" + started["id"].(string)
	half := len(content) / 2
	if code, _, data := w.call("PATCH", path, user, bytes.NewReader(content[:half]), map[string]string{"Upload-Offset": "0"}); code != 204 {
		w.t.Fatalf("first part: %d %s", code, data)
	}
	if code, h, _ := w.call("HEAD", path, user, nil, nil); code != 200 || h.Get("Upload-Offset") != strconv.Itoa(half) {
		w.t.Fatalf("resume: %d %s", code, h.Get("Upload-Offset"))
	}
	if code, _, _ := w.call("PATCH", path, user, bytes.NewReader(content[half:]), map[string]string{"Upload-Offset": "0"}); code != 409 {
		w.t.Fatalf("wrong offset accepted: %d", code)
	}
	code, _, data := w.call("PATCH", path, user, bytes.NewReader(content[half:]), map[string]string{"Upload-Offset": strconv.Itoa(half)})
	if code != 201 {
		w.t.Fatalf("last part: %d %s", code, data)
	}
	var out map[string]string
	_ = json.Unmarshal(data, &out)
	return out["book_id"]
}

func setup(t *testing.T, maxStreams int) *world {
	t.Helper()
	url := os.Getenv("PERCOLATE_TEST_DATABASE")
	if url == "" {
		t.Skip("no test database; run scripts/integration.sh")
	}
	s, err := store.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := config.Config{Name: "T", SupabaseURL: "https://x.supabase.co", SupabaseAnonKey: "anon", MaxStreams: maxStreams}
	w := &world{t: t, s: s, dir: dir, srv: httptest.NewServer(New(c, s, auth.New(c.SupabaseURL, secret), root, nil)), admin: id(1)}
	t.Cleanup(w.srv.Close)
	return w
}

func TestJoinUploadAndStream(t *testing.T) {
	w := setup(t, 15)
	owner, friend := id(2), id(3)
	for _, u := range []string{w.admin, owner, friend} {
		w.exec(`insert into auth.users (id) values ($1) on conflict do nothing`, u)
	}
	w.exec(`insert into public.profiles (id, username, display_name) values ($1, 'admin_t', 'A') on conflict do nothing`, w.admin)
	w.exec(`insert into private.staff values ($1) on conflict do nothing`, w.admin)

	// no profile yet: nothing works
	w.json("POST", "/api/v1/uploads", owner, map[string]any{"name": "a.m4b", "size": 3}, 403)
	w.json("POST", "/api/v1/invites/redeem", "", map[string]any{}, 401)
	w.json("POST", "/api/v1/invites/redeem", owner, map[string]any{"code": "nope", "username": "owner_t", "display_name": "O"}, 403)

	for i, u := range []string{owner, friend} {
		code := fmt.Sprintf("code-%d-%d", i, time.Now().UnixNano())
		w.exec(`insert into public.invites (code_hash, created_by) values (sha256(convert_to($1,'utf8')), $2)`, code, w.admin)
		w.json("POST", "/api/v1/invites/redeem", u, map[string]any{"code": code, "username": fmt.Sprintf("member_%d_t", i), "display_name": "M"}, 200)
	}

	// uploading needs the admin's permission
	w.json("POST", "/api/v1/uploads", owner, map[string]any{"name": "a.m4b", "size": 3}, 403)
	w.exec(`insert into public.member_permissions values ($1, true, true, 0)`, owner)
	w.json("POST", "/api/v1/uploads", owner, map[string]any{"name": "virus.exe", "size": 3}, 400)
	w.json("POST", "/api/v1/uploads", owner, map[string]any{"name": "huge.m4b", "size": int64(1) << 40}, 507)

	content := bytes.Repeat([]byte("percolate-audio!"), 4096)
	book := w.upload(owner, "../../The Book.m4b", content)

	files := w.json("GET", "/api/v1/books/"+book+"/files", owner, nil, 200)
	if files["access"] != "own" {
		t.Fatalf("access: %v", files["access"])
	}
	file := files["files"].([]any)[0].(map[string]any)["id"].(string)
	link := w.json("POST", "/api/v1/files/"+file+"/link", owner, nil, 200)["url"].(string)

	code, h, data := w.call("GET", link, "", nil, map[string]string{"Range": "bytes=16-31"})
	if code != 206 || string(data) != "percolate-audio!" || h.Get("Content-Type") != "audio/mp4" {
		t.Fatalf("range: %d %q %s", code, data, h.Get("Content-Type"))
	}
	if code, _, data := w.call("GET", link, "", nil, nil); code != 200 || !bytes.Equal(data, content) {
		t.Fatalf("whole file: %d, %d bytes", code, len(data))
	}

	// someone else can't see that it exists, until it's shared
	w.json("GET", "/api/v1/books/"+book+"/files", friend, nil, 404)
	w.json("POST", "/api/v1/files/"+file+"/link", friend, nil, 404)
	w.exec(`insert into public.book_rules (book_id, person_id, allow) values ($1, $2, true)`, book, friend)
	theirs := w.json("POST", "/api/v1/files/"+file+"/link", friend, nil, 200)["url"].(string)
	if code, _, _ := w.call("GET", theirs, "", nil, nil); code != 200 {
		t.Fatalf("shared: %d", code)
	}
	// and an old link stops working once sharing ends
	w.exec(`delete from public.book_rules where book_id = $1`, book)
	if code, _, _ := w.call("GET", theirs, "", nil, nil); code != 404 {
		t.Fatalf("revoked link still streams: %d", code)
	}

	// the same content again is stored once
	second := w.upload(owner, "Copy.m4b", content)
	var keys int
	if err := w.s.Pool().QueryRow(context.Background(),
		`select count(distinct storage_key) from public.media_files where book_id in ($1, $2)`, book, second).Scan(&keys); err != nil || keys != 1 {
		t.Fatalf("stored %d times: %v", keys, err)
	}
}

func TestFifteenAtOnce(t *testing.T) {
	w := setup(t, 15)
	admin := id(100)
	w.exec(`insert into auth.users (id) values ($1) on conflict do nothing`, admin)
	w.exec(`insert into public.profiles (id, username, display_name) values ($1, 'load_t', 'L') on conflict do nothing`, admin)
	w.exec(`insert into private.staff values ($1) on conflict do nothing`, admin)
	book := w.upload(admin, "Load.m4b", bytes.Repeat([]byte{7}, 4<<20))
	w.exec(`update public.books set visibility = 'public' where id = $1`, book)
	file := w.json("GET", "/api/v1/books/"+book+"/files", admin, nil, 200)["files"].([]any)[0].(map[string]any)["id"].(string)

	var wg sync.WaitGroup
	got := make([]int, 15)
	for i := range got {
		u := id(200 + i)
		w.exec(`insert into auth.users (id) values ($1) on conflict do nothing`, u)
		w.exec(`insert into public.profiles (id, username, display_name) values ($1, $2, 'L') on conflict do nothing`, u, fmt.Sprintf("listener_%d", i))
		url := w.json("POST", "/api/v1/files/"+file+"/link", u, nil, 200)["url"].(string)
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _, data := w.call("GET", url, "", nil, nil)
			if code == 200 && len(data) == 4<<20 {
				got[i] = 1
			}
		}()
	}
	wg.Wait()
	for i, ok := range got {
		if ok != 1 {
			t.Errorf("listener %d did not get the whole file", i)
		}
	}
	// all fifteen places are still held briefly, so a sixteenth person waits
	u := id(300)
	w.exec(`insert into auth.users (id) values ($1) on conflict do nothing`, u)
	w.exec(`insert into public.profiles (id, username, display_name) values ($1, 'extra_t', 'E') on conflict do nothing`, u)
	url := w.json("POST", "/api/v1/files/"+file+"/link", u, nil, 200)["url"].(string)
	if code, _, _ := w.call("GET", url, "", nil, nil); code != 503 {
		t.Errorf("sixteenth listener: %d", code)
	}
}

func TestAdminRoutes(t *testing.T) {
	w := setup(t, 15)
	admin, member := id(200), id(201)
	for _, u := range []string{admin, member} {
		w.exec(`insert into auth.users (id) values ($1) on conflict do nothing`, u)
	}
	w.exec(`insert into public.profiles (id, username, display_name) values ($1, 'routes_a', 'A'), ($2, 'routes_m', 'M') on conflict do nothing`, admin, member)
	w.exec(`insert into private.staff values ($1) on conflict do nothing`, admin)
	get := func(path, user, level string) int {
		code, _, _ := w.call("GET", path, "", nil, map[string]string{"Authorization": "Bearer " + tokenAt(t, user, level)})
		return code
	}
	for _, path := range []string{"/api/v1/admin/streams", "/api/v1/admin/logs", "/api/v1/admin/health"} {
		if code := get(path, admin, "aal2"); code != 200 {
			t.Errorf("%s as admin: %d", path, code)
		}
		if code := get(path, admin, "aal1"); code != 403 {
			t.Errorf("%s without a second factor: %d", path, code)
		}
		if code := get(path, member, "aal2"); code != 403 {
			t.Errorf("%s as a member: %d", path, code)
		}
	}
	// someone who just saved a place is listening, with or without a file being sent; an old place brought in isn't
	listening := func() string {
		_, _, raw := w.call("GET", "/api/v1/admin/streams", "", nil, map[string]string{"Authorization": "Bearer " + tokenAt(t, admin, "aal2")})
		return string(raw)
	}
	w.exec(`insert into public.books (id, title) values ($1, 'Heard') on conflict do nothing`, id(212))
	defer w.exec(`delete from public.books where id = $1`, id(212))
	w.exec(`insert into public.progress (user_id, book_id, medium, percent, recorded_at) values ($1, $2, 'audio', 1, now() - interval '1 day')`, member, id(212))
	if got := listening(); strings.Contains(got, member) {
		t.Errorf("an old place counts as listening: %s", got)
	}
	w.exec(`update public.progress set recorded_at = now(), updated_at = now() where user_id = $1`, member)
	if got := listening(); !strings.Contains(got, `"listening":["`+member+`"]`) {
		t.Errorf("listening: %s", got)
	}
	// the overview counts what its pages list: not cancelled jobs, nor copies of deleted books
	overview := func() (failed, twice float64) {
		_, _, raw := w.call("GET", "/api/v1/admin/overview", "", nil, map[string]string{"Authorization": "Bearer " + tokenAt(t, admin, "aal2")})
		var o struct {
			Failed float64 `json:"failed_jobs"`
			Twice  float64 `json:"duplicates"`
		}
		if err := json.Unmarshal(raw, &o); err != nil {
			t.Fatal(err)
		}
		return o.Failed, o.Twice
	}
	failed, twice := overview()
	w.exec(`insert into public.jobs (kind, status, error) values ('scan', 'failed', 'cancelled'), ('scan', 'failed', 'broken')`)
	w.exec(`insert into public.books (id, title) values ($1, 'One'), ($2, 'Two')`, id(210), id(211))
	defer w.exec(`delete from public.books where id in ($1, $2)`, id(210), id(211))
	w.exec(`insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes, sha256)
		values ($1, 'audio', 'twice/1.m4b', 'audio/mp4', 1, sha256('twice')), ($2, 'audio', 'twice/2.m4b', 'audio/mp4', 1, sha256('twice'))`, id(210), id(211))
	if f, d := overview(); f != failed+1 || d != twice+1 {
		t.Errorf("counts: %v failed and %v twice, from %v and %v", f, d, failed, twice)
	}
	w.exec(`update public.books set deleted_at = now() where id = $1`, id(211))
	if _, d := overview(); d != twice {
		t.Errorf("a deleted copy still counts: %v", d)
	}
	// the name and limit chosen on the admin page are used
	w.exec(`update public.server_settings set value = '"Home shelf"' where key = 'server_name'`)
	defer w.exec(`update public.server_settings set value = '""' where key = 'server_name'`)
	if got := setup(t, 15).json("GET", "/api/v1/server", "", nil, 200)["name"]; got != "Home shelf" {
		t.Errorf("name: %v", got)
	}
}
