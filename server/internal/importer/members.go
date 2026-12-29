package importer

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Accounts makes sign-ins for people who have none.
type Accounts interface {
	CreateMember(ctx context.Context, email string) (string, error)
}

var notInUsername = regexp.MustCompile(`[^a-z0-9_]+`)

// username makes another server's name fit: 3 to 30 of a-z, 0-9 and _.
func username(name string) string {
	s := strings.Trim(notInUsername.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if len(s) > 26 { // room for a number if it is taken
		s = s[:26]
	}
	for len(s) < 3 {
		s += "_"
	}
	return s
}

// member finds the Percolate person who is this Audiobookshelf one: by a name given on the
// command line, then by email address, then by the same username. With maker, someone not found
// is given an account for their address; their username alone is not trusted then, since it may
// be another person's. The id is empty for someone left out, and in a dry run for someone who
// would be new.
func member(ctx context.Context, db *pgxpool.Pool, maker Accounts, u absUser, given string, dryRun bool, rep *ProgressReport) (string, error) {
	find := func(sql, by string) (id string, err error) {
		err = db.QueryRow(ctx, sql, by).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return id, err
	}
	const byName = `select id::text from public.profiles where username = $1`
	if given != "" {
		return find(byName, given)
	}
	email := strings.ToLower(strings.TrimSpace(u.Email))
	var account string
	if email != "" {
		id, err := find(`select p.id::text from public.profiles p join auth.users a on a.id = p.id
			where lower(a.email) = $1`, email)
		if err != nil || id != "" {
			return id, err
		}
		// signed up before, or an earlier run stopped half way
		if account, err = find(`select id::text from auth.users where lower(email) = $1`, email); err != nil {
			return "", err
		}
	}
	if maker == nil {
		return find(byName, strings.ToLower(u.Username))
	}
	if email == "" || (u.Active != nil && !*u.Active) {
		return "", nil
	}
	rep.NewAccounts = append(rep.NewAccounts, u.Username)
	if dryRun {
		return "", nil
	}
	if account == "" {
		var err error
		if account, err = maker.CreateMember(ctx, email); err != nil {
			return "", fmt.Errorf("making their account: %w", err)
		}
	}
	name := strings.TrimSpace(u.Username)
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}
	if name == "" {
		name = username(u.Username)
	}
	base := username(u.Username)
	for n := 1; n < 100; n++ {
		try := base
		if n > 1 {
			try = fmt.Sprintf("%s_%d", base, n)
		}
		_, err := db.Exec(ctx, `insert into public.profiles (id, username, display_name) values ($1, $2, $3)`, account, try, name)
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.ConstraintName == "profiles_username_key" {
			continue
		}
		return account, err
	}
	return "", errors.New("no free username")
}
