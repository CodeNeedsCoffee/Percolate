//go:build integration

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestImportFromTheAdminPage(t *testing.T) {
	w := setup(t, 15)
	admin, member := id(220), id(221)
	for _, u := range []string{admin, member} {
		w.exec(`insert into auth.users (id) values ($1) on conflict do nothing`, u)
	}
	w.exec(`insert into public.profiles (id, username, display_name) values ($1, 'import_a', 'A'), ($2, 'import_m', 'M') on conflict do nothing`, admin, member)
	w.exec(`insert into private.staff values ($1) on conflict do nothing`, admin)

	old := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer the-key" {
			res.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/users":
			fmt.Fprint(res, `{"users":[{"id":"u1","username":"me-there"}]}`)
		case "/api/users/u1":
			fmt.Fprint(res, `{}`)
		default:
			fmt.Fprint(res, `{}`)
		}
	}))
	defer old.Close()

	send := func(user, level string, body map[string]any) (int, string) {
		b, _ := json.Marshal(body)
		code, _, data := w.call("POST", "/api/v1/admin/import/audiobookshelf", "", bytes.NewReader(b),
			map[string]string{"Authorization": "Bearer " + tokenAt(t, user, level)})
		return code, string(data)
	}
	good := map[string]any{"url": old.URL, "token": "the-key", "me": "me-there", "dry_run": true}
	with := func(k string, v any) map[string]any {
		out := map[string]any{}
		for key, value := range good {
			out[key] = value
		}
		out[k] = v
		return out
	}
	for name, c := range map[string]struct {
		user, level string
		body        map[string]any
		want        int
	}{
		"a member":        {member, "aal2", good, 403},
		"one factor only": {admin, "aal1", good, 403},
		"no address":      {admin, "aal2", with("url", "not an address"), 400},
		"a wrong key":     {admin, "aal2", with("token", "other"), 400},
		"a wrong name":    {admin, "aal2", with("me", "nobody"), 400},
	} {
		if code, data := send(c.user, c.level, c.body); code != c.want {
			t.Errorf("%s: %d %s", name, code, data)
		}
	}
	code, data := send(admin, "aal2", good)
	if code != 202 {
		t.Fatalf("start: %d %s", code, data)
	}
	var job struct{ Job string }
	_ = json.Unmarshal([]byte(data), &job)
	var status, detail string
	for i := 0; i < 100; i++ {
		if err := w.s.Pool().QueryRow(context.Background(), `select status, detail::text from public.jobs where id = $1`, job.Job).Scan(&status, &detail); err != nil {
			t.Fatal(err)
		}
		if status != "running" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if status != "done" || !strings.Contains(detail, `"people": 1`) || strings.Contains(detail, "the-key") {
		t.Fatalf("job: %s %s", status, detail)
	}
}
