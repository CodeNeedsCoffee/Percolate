//go:build integration

package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/accounts"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
)

func TestDeleteAccount(t *testing.T) {
	w := setup(t, 15)
	// a stand-in for the sign-in service that removes the account as the real one does
	signIn := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		user, ok := strings.CutPrefix(r.URL.Path, "/admin/users/")
		if r.Method != http.MethodDelete || !ok || r.Header.Get("Authorization") != "Bearer service" {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		tag, err := w.s.Pool().Exec(context.Background(), `delete from auth.users where id = $1`, user)
		if err != nil {
			t.Error(err)
			rw.WriteHeader(http.StatusInternalServerError)
		} else if tag.RowsAffected() == 0 {
			rw.WriteHeader(http.StatusNotFound)
		}
	}))
	defer signIn.Close()
	root, err := os.OpenRoot(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	c := config.Config{Name: "T", SupabaseURL: "https://x.supabase.co", SupabaseAnonKey: "anon", MaxStreams: 15}
	srv := httptest.NewServer(New(c, w.s, auth.New(c.SupabaseURL, secret), root, accounts.New(signIn.URL, "service")))
	defer srv.Close()
	w.srv = srv

	admin, guardian, child, friend := w.admin, id(20), id(21), id(22)
	w.exec(`delete from auth.users where id in ($1, $2, $3)`, guardian, child, friend)
	for i, u := range []string{admin, guardian, child, friend} {
		w.exec(`insert into auth.users (id) values ($1) on conflict do nothing`, u)
		w.exec(`insert into public.profiles (id, username, display_name) values ($1, $2, 'D') on conflict do nothing`,
			u, []string{"admin_t", "guardian_d", "child_d", "friend_d"}[i])
	}
	w.exec(`insert into private.staff values ($1) on conflict do nothing`, admin)
	w.exec(`delete from private.staff where user_id <> $1`, admin)
	w.exec(`insert into public.account_limits (user_id, guardian_id, max_age) values ($1, $2, 10)`, child, guardian)
	w.exec(`insert into public.member_permissions values ($1, true, true, 0)`, guardian)
	book := w.upload(guardian, "mine.m4b", bytes.Repeat([]byte("delete-me"), 100))
	var circle, key string
	if err := w.s.Pool().QueryRow(context.Background(), `insert into public.groups (name, owner_id) values ('Kept', $1) returning id::text`, guardian).Scan(&circle); err != nil {
		t.Fatal(err)
	}
	w.exec(`insert into public.group_members (group_id, user_id) values ($1, $2)`, circle, friend)
	_ = w.s.Pool().QueryRow(context.Background(), `select storage_key from public.media_files where book_id = $1`, book).Scan(&key)

	yes := map[string]any{"confirm": "DELETE"}
	w.json("DELETE", "/api/v1/account", "", yes, 401)
	w.json("DELETE", "/api/v1/account", guardian, map[string]any{}, 400)
	w.json("DELETE", "/api/v1/account", child, yes, 403)
	w.json("DELETE", "/api/v1/account", admin, yes, 409)
	if got := w.json("DELETE", "/api/v1/account", guardian, yes, 200)["accounts_deleted"]; got != float64(2) {
		t.Fatalf("deleted %v accounts", got)
	}
	var people, books, queued, owned int
	if err := w.s.Pool().QueryRow(context.Background(), `select
		(select count(*) from public.profiles where id in ($1, $2)),
		(select count(*) from public.books where id = $3),
		(select count(*) from private.files_to_delete where storage_key = $4),
		(select count(*) from public.groups where id = $5 and owner_id = $6)`,
		guardian, child, book, key, circle, friend).Scan(&people, &books, &queued, &owned); err != nil {
		t.Fatal(err)
	}
	if people != 0 || books != 0 || queued != 1 || owned != 1 {
		t.Fatalf("people %d, books %d, queued files %d, circle handed over %d", people, books, queued, owned)
	}
}
