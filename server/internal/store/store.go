// Package store is the server's view of the database. Questions about what a user may do are
// asked as that user, so the database's own rules answer them.
package store

import (
	"context"
	"encoding/hex"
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
	ID      string `json:"id"`
	BookID  string `json:"-"`
	Kind    string `json:"kind"`
	Ordinal int    `json:"ordinal"`
	Mime    string `json:"mime_type"`
	Size    int64  `json:"size_bytes"`
	Key     string `json:"-"`
}

const fileColumns = `id::text, book_id::text, kind::text, ordinal, mime_type, size_bytes, storage_key`

func scanFile(row pgx.CollectableRow) (File, error) {
	var f File
	err := row.Scan(&f.ID, &f.BookID, &f.Kind, &f.Ordinal, &f.Mime, &f.Size, &f.Key)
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
