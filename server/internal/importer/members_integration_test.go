//go:build integration

package importer

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// signIns stands in for the sign-in service: an account is a row in auth.users.
type signIns struct {
	db   *pgxpool.Pool
	made []string
}

func (s *signIns) CreateMember(ctx context.Context, email string) (id string, err error) {
	s.made = append(s.made, email)
	err = s.db.QueryRow(ctx, `insert into auth.users (id, email) values (gen_random_uuid(), $1) returning id::text`, email).Scan(&id)
	return id, err
}

func TestAccountsForPeopleMovingIn(t *testing.T) {
	ctx := context.Background()
	db, err := pgxpool.New(ctx, os.Getenv("PERCOLATE_TEST_DATABASE"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	for _, q := range []string{
		`alter table auth.users add column if not exists email text`,
		`delete from auth.users where email like '%@move.test'`,
		// someone already here under another username
		`insert into auth.users (id, email) values ('00000000-0000-0000-0000-00000000ac01', 'here@move.test')`,
		`insert into public.profiles (id, username, display_name) values ('00000000-0000-0000-0000-00000000ac01', 'mv_here', 'Here')`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	maker := &signIns{db: db}
	off := false
	people := []absUser{
		{ID: "1", Username: "Someone Else", Email: "HERE@move.test"}, // found by address
		{ID: "2", Username: "Mv.New Person", Email: "new@move.test"},
		{ID: "3", Username: "mv_here", Email: "other@move.test"}, // the name is taken by another person
		{ID: "4", Username: "mv_nomail"},
		{ID: "5", Username: "mv_gone", Email: "gone@move.test", Active: &off},
	}
	run := func(dry bool) (ids []string, rep ProgressReport) {
		for _, u := range people {
			id, err := member(ctx, db, maker, u, "", dry, &rep)
			if err != nil {
				t.Fatal(u.Username, err)
			}
			ids = append(ids, id)
		}
		return ids, rep
	}
	trial, rep := run(true)
	if len(maker.made) != 0 || !slices.Equal(rep.NewAccounts, []string{"Mv.New Person", "mv_here"}) || trial[1] != "" {
		t.Fatalf("dry run: %v %+v", maker.made, rep)
	}
	ids, _ := run(false)
	if ids[0] != "00000000-0000-0000-0000-00000000ac01" || ids[1] == "" || ids[2] == "" || ids[2] == ids[0] || ids[3] != "" || ids[4] != "" {
		t.Fatalf("ids: %v", ids)
	}
	for id, want := range map[string]string{ids[1]: "mv_new_person", ids[2]: "mv_here_2"} {
		var name string
		if err := db.QueryRow(ctx, `select username from public.profiles where id = $1`, id).Scan(&name); err != nil || name != want {
			t.Fatalf("username %q, want %q: %v", name, want, err)
		}
	}
	again, rep := run(false)
	if len(maker.made) != 2 || len(rep.NewAccounts) != 0 || !slices.Equal(again, ids) {
		t.Fatalf("second run: %v %v %+v", maker.made, again, rep)
	}
}
