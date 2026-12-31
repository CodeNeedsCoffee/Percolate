// Package store is the server's view of the database. Questions about what a user may do are
// asked as that user, so the database's own rules answer them.
package store

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
)

// Errors callers turn into responses.
var (
	ErrNotAllowed = errors.New("not allowed")
	ErrNotFound   = errors.New("not found")
	ErrFull       = errors.New("storage limit reached")
	ErrTaken      = errors.New("already taken")
	ErrLastAdmin  = errors.New("the only admin")
	ErrInvalid    = errors.New("not a valid value")
)

// Store holds the database connections.
type Store struct{ pool *pgxpool.Pool }

// Open connects with the server's own role.
func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool}, nil
}

// Close releases the connections.
func (s *Store) Close() { s.pool.Close() }

// Pool is for tests.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// asUser runs f with the database seeing the request as the user.
func (s *Store) asUser(ctx context.Context, u auth.User, f func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `select set_config('request.jwt.claims', $1, true)`, u.Claims); err != nil {
		return err
	}
	if u.AdminPage {
		if _, err := tx.Exec(ctx, `select set_config('request.headers', '{"x-percolate-page":"admin"}', true)`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `set local role authenticated`); err != nil {
		return err
	}
	if err := f(tx); err != nil {
		return translate(err)
	}
	return translate(tx.Commit(ctx))
}

func translate(err error) error {
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case errors.As(err, &pg) && pg.Code == "42501":
		return ErrNotAllowed
	case errors.As(err, &pg) && pg.Code == "53100":
		return ErrFull
	}
	return err
}

// File is one stored file of a book.
type File struct {
	ID       string `json:"id"`
	BookID   string `json:"-"`
	Kind     string `json:"kind"`
	Ordinal  int    `json:"ordinal"`
	Mime     string `json:"mime_type"`
	Size     int64  `json:"size_bytes"`
	Duration int64  `json:"duration_ms"`
	Key      string `json:"-"`
}

const fileColumns = `id::text, book_id::text, kind::text, ordinal, mime_type, size_bytes, storage_key, coalesce(duration_ms, 0)`

func scanFile(row pgx.CollectableRow) (File, error) {
	var f File
	err := row.Scan(&f.ID, &f.BookID, &f.Kind, &f.Ordinal, &f.Mime, &f.Size, &f.Key, &f.Duration)
	return f, err
}

// BookFiles lists a book's files with how the user may use them: "own" or "loan".
func (s *Store) BookFiles(ctx context.Context, u auth.User, book string) (access string, files []File, err error) {
	err = s.asUser(ctx, u, func(tx pgx.Tx) error {
		var a *string
		if err := tx.QueryRow(ctx, `select public.book_access($1)`, book).Scan(&a); err != nil {
			return err
		}
		if a == nil {
			return ErrNotFound // don't reveal that a book exists
		}
		access = *a
		rows, err := tx.Query(ctx, `select `+fileColumns+` from public.media_files where book_id = $1 order by kind, ordinal`, book)
		if err != nil {
			return err
		}
		files, err = pgx.CollectRows(rows, scanFile)
		return err
	})
	return access, files, err
}

// PaperCover is the cover of someone else's paper book, for whoever may see it on a shelf.
func (s *Store) PaperCover(ctx context.Context, u auth.User, book string) ([]File, error) {
	var shown bool
	if err := s.asUser(ctx, u, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select public.paper_shown($1)`, book).Scan(&shown)
	}); err != nil {
		return nil, err
	}
	if !shown {
		return nil, ErrNotFound
	}
	key, mime, err := s.Cover(ctx, book)
	return []File{{Kind: "cover", Key: key, Mime: mime}}, err
}

// OwnsPaper says whether the book is a paper copy of this person's.
func (s *Store) OwnsPaper(ctx context.Context, user, book string) (ok bool, err error) {
	err = s.pool.QueryRow(ctx, `select exists (select 1 from public.books
		where id::text = $1 and owner_id = $2 and is_paper and deleted_at is null)`, book, user).Scan(&ok)
	return ok, err
}

// Limited says whether someone else decides what this account may see.
func (s *Store) Limited(ctx context.Context, user string) (limited bool, err error) {
	err = s.pool.QueryRow(ctx, `select exists (select 1 from public.account_limits where user_id = $1)`, user).Scan(&limited)
	return limited, err
}

// ReadableFile returns a file only if the user may read its book right now.
func (s *Store) ReadableFile(ctx context.Context, u auth.User, file string) (f File, err error) {
	err = s.asUser(ctx, u, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `select `+fileColumns+` from public.media_files
			where id = $1 and public.book_access(book_id) is not null`, file)
		if err != nil {
			return err
		}
		f, err = pgx.CollectExactlyOneRow(rows, scanFile)
		return err
	})
	return f, err
}

// UploadRoom is how many more bytes the user may store, and ErrNotAllowed if they may not upload.
func (s *Store) UploadRoom(ctx context.Context, u auth.User) (int64, error) {
	var may bool
	if err := s.pool.QueryRow(ctx, `select private.may($1, 'upload')`, u.ID).Scan(&may); err != nil {
		return 0, translate(err)
	}
	if !may {
		return 0, ErrNotAllowed
	}
	var used, limit int64
	err := s.asUser(ctx, u, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select used_bytes, limit_bytes from public.my_storage()`).Scan(&used, &limit)
	})
	return max(limit-used, 0), err
}

// NewUpload describes a finished upload to be recorded.
type NewUpload struct {
	Owner, Title, Kind, Mime, Key string
	Size                          int64
	SHA256                        []byte
}

// ExistingKey returns where identical content is already stored, so it is kept once.
func (s *Store) ExistingKey(ctx context.Context, sum []byte) (string, bool, error) {
	var key string
	err := s.pool.QueryRow(ctx, `select storage_key from public.media_files where sha256 = decode($1, 'hex') limit 1`,
		hex.EncodeToString(sum)).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return key, err == nil, err
}

// AddBook records a new book, private to its uploader. The database checks permission and space again.
func (s *Store) AddBook(ctx context.Context, n NewUpload) (book string, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := tx.QueryRow(ctx, `insert into public.books (owner_id, title) values ($1, $2) returning id::text`,
		n.Owner, n.Title).Scan(&book); err != nil {
		return "", translate(err)
	}
	if _, err := tx.Exec(ctx, `insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes, sha256)
		values ($1, $2, $3, $4, $5, $6)`, book, n.Kind, n.Key, n.Mime, n.Size, n.SHA256); err != nil {
		return "", translate(err)
	}
	return book, translate(tx.Commit(ctx))
}

// AddFile adds a further file to a book the uploader owns, such as the next part of an audiobook.
func (s *Store) AddFile(ctx context.Context, book string, n NewUpload) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// the lock keeps two parts from taking the same place
	if err := tx.QueryRow(ctx, `select id from public.books where id = $1 and owner_id = $2 for update`,
		book, n.Owner).Scan(new(string)); err != nil {
		return translate(err)
	}
	if _, err := tx.Exec(ctx, `insert into public.media_files (book_id, kind, ordinal, storage_key, mime_type, size_bytes, sha256)
		values ($1, $2, (select coalesce(max(ordinal) + 1, 0) from public.media_files where book_id = $1 and kind = $2::public.file_kind),
		$3, $4, $5, $6)`, book, n.Kind, n.Key, n.Mime, n.Size, n.SHA256); err != nil {
		return translate(err)
	}
	// worked out again once every part has been measured
	if _, err := tx.Exec(ctx, `update public.books set duration_ms = null where id = $1 and $2 = 'audio'`, book, n.Kind); err != nil {
		return translate(err)
	}
	return translate(tx.Commit(ctx))
}

// OwnsBook says whether the book is this person's and can take more files.
func (s *Store) OwnsBook(ctx context.Context, user, book string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `select exists (select 1 from public.books
		where id::text = $1 and owner_id = $2 and deleted_at is null and not is_paper)`, book, user).Scan(&ok)
	return ok, err
}

// Join creates the profile of a newly signed-up user and uses up their invite, together or not
// at all. It returns who invited them.
func (s *Store) Join(ctx context.Context, user, code, username, name string) (inviter string, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `insert into public.profiles (id, username, display_name) values ($1, $2, $3)`,
		user, username, name); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return "", ErrTaken
		}
		if errors.As(err, &pg) && pg.Code == "23514" {
			return "", ErrInvalid
		}
		return "", translate(err)
	}
	if err := tx.QueryRow(ctx, `select private.redeem_invite($1, $2)::text`, code, user).Scan(&inviter); err != nil {
		return "", translate(err)
	}
	return inviter, translate(tx.Commit(ctx))
}

// RequireAdmin fails unless the database counts this session as an admin's.
func (s *Store) RequireAdmin(ctx context.Context, u auth.User) error {
	return s.asUser(ctx, u, func(tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `select private.is_staff() and private.mfa_ok()`).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotAllowed
		}
		return nil
	})
}

// RequireRoot fails unless the session is a root account's, on the admin page.
func (s *Store) RequireRoot(ctx context.Context, u auth.User) error {
	return s.asUser(ctx, u, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `select private.must_root()`)
		return err
	})
}

// RedeemPairing uses up a child's pairing code.
func (s *Store) RedeemPairing(ctx context.Context, code string) (child string, err error) {
	err = s.pool.QueryRow(ctx, `select private.redeem_pairing($1)::text`, code).Scan(&child)
	return child, translate(err)
}

// UseRecoveryCode uses up one of the user's recovery codes.
func (s *Store) UseRecoveryCode(ctx context.Context, user, code string) error {
	var ok bool
	if err := s.pool.QueryRow(ctx, `select private.use_recovery_code($1, $2)`, user, code).Scan(&ok); err != nil {
		return translate(err)
	}
	if !ok {
		return ErrNotAllowed
	}
	return nil
}

// AddChild records a child's profile and limits.
func (s *Store) AddChild(ctx context.Context, id, username, name, guardian string, maxAge int) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `insert into public.profiles (id, username, display_name) values ($1, $2, $3)`, id, username, name)
	if err == nil {
		_, err = tx.Exec(ctx, `insert into public.account_limits (user_id, guardian_id, max_age) values ($1, $2, $3)`, id, guardian, maxAge)
	}
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return ErrTaken
		}
		if errors.As(err, &pg) && (pg.Code == "23514" || pg.Code == "23503" || pg.Code == "22P02") {
			return ErrInvalid
		}
		return translate(err)
	}
	return translate(tx.Commit(ctx))
}

// Overview is what the admin screen needs attention on.
func (s *Store) Overview(ctx context.Context, u auth.User) (map[string]any, error) {
	out := map[string]any{}
	var raw []byte
	err := s.pool.QueryRow(ctx, `select jsonb_build_object(
		'failed_jobs', (select count(*) from public.jobs where status = 'failed' and error is distinct from 'cancelled' and detail ->> 'dismissed' is null and created_at > now() - interval '7 days'),
		'duplicates', (select count(*) from private.duplicate_sets()),
		'open_reports', (select count(*) from public.reports where resolved_at is null),
		'books', (select count(*) from public.books where deleted_at is null and not is_paper),
		'members', (select count(*) from public.profiles),
		'last_backup', (select max(finished_at) from public.jobs where kind = 'backup' and status = 'done'),
		'jobs', coalesce((select jsonb_agg(j) from (select id, kind, status, error, created_at, detail from public.jobs order by created_at desc limit 20) j), '[]'))`).Scan(&raw)
	if err != nil {
		return nil, translate(err)
	}
	return out, json.Unmarshal(raw, &out)
}

// Listening is who has saved an audio place in the last moments. A player reads well ahead of
// where it is, or plays a download, so someone can be listening with no file being sent.
func (s *Store) Listening(ctx context.Context) ([]string, error) {
	// recorded_at too: an import writes old places now, and that isn't listening
	rows, err := s.pool.Query(ctx, `select distinct user_id::text from public.progress where medium = 'audio'
		and updated_at > now() - interval '45 seconds' and recorded_at > now() - interval '10 minutes'`)
	if err != nil {
		return nil, translate(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if ids == nil {
		ids = []string{}
	}
	return ids, translate(err)
}

// QueueJob asks the worker to do something now.
func (s *Store) QueueJob(ctx context.Context, kind, by string) error {
	_, err := s.pool.Exec(ctx, `insert into public.jobs (kind, created_by) values ($1, $2)`, kind, by)
	return translate(err)
}

// CreateAdmin gives an existing sign-in a profile and admin rights.
func (s *Store) CreateAdmin(ctx context.Context, id, username, name string) error {
	_, err := s.pool.Exec(ctx, `with p as (insert into public.profiles (id, username, display_name) values ($1, $2, $3)
		on conflict (id) do update set id = excluded.id returning id)
		insert into private.staff select id from p on conflict do nothing`, id, username, name)
	return translate(err)
}

// Member is one row of the admin's member list.
type Member struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Admin       bool   `json:"admin"`
	Child       bool   `json:"child"`
	CanUpload   bool   `json:"can_upload"`
	CanShare    bool   `json:"can_share"`
	Invites     int    `json:"invite_limit"`
	SeesMine    bool   `json:"sees_my_books"` // the asking admin shares all their books with them
}

// Members lists everyone. Callers check the request is an admin's first.
func (s *Store) Members(ctx context.Context, asking string) ([]Member, error) {
	rows, err := s.pool.Query(ctx, `select p.id::text, p.username, p.display_name,
		exists (select 1 from private.staff x where x.user_id = p.id),
		exists (select 1 from public.account_limits l where l.user_id = p.id),
		coalesce(m.can_upload, false), coalesce(m.can_share, false), coalesce(m.invite_limit, 0),
		exists (select 1 from public.library_access a join public.libraries l on l.id = a.library_id
			where l.all_books and l.owner_id = $1 and a.person_id = p.id)
		from public.profiles p left join public.member_permissions m on m.user_id = p.id order by p.display_name`, asking)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Member])
}

// SetPermissions changes what a member may do, as the admin.
func (s *Store) SetPermissions(ctx context.Context, u auth.User, member string, upload, share bool, invites int) error {
	if invites < 0 || invites > 1000 {
		return ErrInvalid
	}
	return s.asUser(ctx, u, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `select public.set_member_permissions($1, $2, $3, $4)`, member, upload, share, invites)
		return err
	})
}

// ShareAll starts or stops sharing all of an admin's books with a member. It is done with the
// server's own role, since an admin need not be able to see the member's profile as a friend.
// The database still checks the sharing permission. Callers check the request is an admin's first.
func (s *Store) ShareAll(ctx context.Context, owner, member string, on bool) error {
	if !on {
		_, err := s.pool.Exec(ctx, `delete from public.library_access a using public.libraries l
			where l.id = a.library_id and l.all_books and l.owner_id = $1 and a.person_id = $2`, owner, member)
		return translate(err)
	}
	if _, err := s.pool.Exec(ctx, `insert into public.libraries (owner_id, name, all_books) values ($1, 'All my books', true)
		on conflict (owner_id) where all_books do nothing`, owner); err != nil {
		return translate(err)
	}
	_, err := s.pool.Exec(ctx, `insert into public.library_access (library_id, person_id)
		select id, $2::uuid from public.libraries where owner_id = $1 and all_books and $1::uuid <> $2::uuid
		on conflict do nothing`, owner, member)
	return translate(err)
}

// CreateNotedInvite is CreateInvite for an admin, who may write who the invite is for.
func (s *Store) CreateNotedInvite(ctx context.Context, u auth.User, note string) (code string, err error) {
	err = s.asUser(ctx, u, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select public.admin_create_invite($1)`, note).Scan(&code)
	})
	return code, err
}

// AccountsToDelete says which accounts go when u deletes theirs: any children they look after,
// then their own, in that order. A child cannot delete their own account, and the only admin
// cannot leave the server without one.
func (s *Store) AccountsToDelete(ctx context.Context, u auth.User) ([]string, error) {
	err := s.asUser(ctx, u, func(tx pgx.Tx) error {
		var ok bool
		// someone never invited has no profile and nothing to protect
		if err := tx.QueryRow(ctx, `select private.mfa_ok()
			or not exists (select 1 from public.profiles where id = auth.uid())`).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotAllowed
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var child, lastAdmin bool
	if err := s.pool.QueryRow(ctx, `select
		exists (select 1 from public.account_limits where user_id = $1),
		exists (select 1 from private.staff where user_id = $1)
		  and not exists (select 1 from private.staff where user_id <> $1)`, u.ID).Scan(&child, &lastAdmin); err != nil {
		return nil, err
	}
	if child {
		return nil, ErrNotAllowed
	}
	if lastAdmin {
		return nil, ErrLastAdmin
	}
	return s.withChildren(ctx, u.ID)
}

func (s *Store) withChildren(ctx context.Context, id string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `select user_id::text from public.account_limits where guardian_id = $1`, id)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return append(ids, id), err
}

// MemberAccounts is what goes when an admin removes a member: the children they look after,
// then the member. An admin has to stop being one first.
func (s *Store) MemberAccounts(ctx context.Context, id string) ([]string, error) {
	var found, admin bool
	if err := s.pool.QueryRow(ctx, `select
		exists (select 1 from public.profiles where id = $1),
		exists (select 1 from private.staff where user_id = $1)`, id).Scan(&found, &admin); err != nil {
		return nil, translate(err)
	}
	if !found {
		return nil, ErrNotFound
	}
	if admin {
		return nil, ErrNotAllowed
	}
	return s.withChildren(ctx, id)
}

// Note writes an admin's action to the audit log.
func (s *Store) Note(ctx context.Context, u auth.User, action, subject string) error {
	return s.asUser(ctx, u, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `select public.admin_note($1, $2)`, action, subject)
		return err
	})
}

// Settings returns the stream limit and server name chosen on the admin page.
func (s *Store) Settings(ctx context.Context) (maxStreams int, name string, err error) {
	err = s.pool.QueryRow(ctx, `select
		coalesce((select (value #>> '{}')::int from public.server_settings where key = 'max_streams'), 0),
		coalesce((select value #>> '{}' from public.server_settings where key = 'server_name'), '')`).Scan(&maxStreams, &name)
	return maxStreams, name, translate(err)
}

// Cover is where a book's cover is kept. It asks as the server: only admin routes may use it.
func (s *Store) Cover(ctx context.Context, book string) (key, mime string, err error) {
	err = s.pool.QueryRow(ctx, `select storage_key, mime_type from public.media_files
		where book_id = $1 and kind = 'cover' order by ordinal limit 1`, book).Scan(&key, &mime)
	return key, mime, translate(err)
}

// SetCover makes the file at key the book's only cover. The old picture is deleted later by
// the same clean-up that handles any removed file.
func (s *Store) SetCover(ctx context.Context, u auth.User, book, key, mime string, size int) error {
	return s.putCover(ctx, u, book, key, mime, size, false)
}

// SetPaperCover does the same for someone's own paper book.
func (s *Store) SetPaperCover(ctx context.Context, u auth.User, book, key, mime string, size int) error {
	return s.putCover(ctx, u, book, key, mime, size, true)
}

func (s *Store) putCover(ctx context.Context, u auth.User, book, key, mime string, size int, paper bool) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := tx.QueryRow(ctx, `select id::text from public.books
		where id = $1 and (not $2 or is_paper and owner_id = $3 and deleted_at is null) for update`, book, paper, u.ID).Scan(new(string)); err != nil {
		return translate(err)
	}
	if _, err := tx.Exec(ctx, `delete from public.media_files where book_id = $1 and kind = 'cover'`, book); err != nil {
		return translate(err)
	}
	if _, err := tx.Exec(ctx, `insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes)
		values ($1, 'cover', $2, $3, $4)`, book, key, mime, size); err != nil {
		return translate(err)
	}
	if !paper { // the log is of what admins do
		if _, err := tx.Exec(ctx, `insert into private.audit_log (actor, action, subject) values ($1, 'book.cover', $2)`, u.ID, book); err != nil {
			return translate(err)
		}
	}
	return translate(tx.Commit(ctx))
}
