package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
)

// Member fails unless this is a member whose session satisfies the database's two-factor rule.
func (s *Store) Member(ctx context.Context, u auth.User) error {
	return s.asUser(ctx, u, func(tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `select private.mfa_ok() and exists (select 1 from public.profiles where id = auth.uid())`).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotAllowed
		}
		return nil
	})
}

// ---------- KOReader ----------

// Reader is one e-reader login.
type Reader struct {
	DeviceID string    `json:"device_id"`
	Name     string    `json:"name"`
	Username string    `json:"username"`
	LastSeen time.Time `json:"last_seen_at"`
}

const maxReaders = 10

// AddReader makes a login for one e-reader. The caller has checked the session with Member.
func (s *Store) AddReader(ctx context.Context, user, name, suffix, keyHash string) (r Reader, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return r, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var count int
	if err := tx.QueryRow(ctx, `select count(*) from public.koreader_credentials where user_id = $1 and revoked_at is null`,
		user).Scan(&count); err != nil {
		return r, err
	}
	if count >= maxReaders {
		return r, ErrNotAllowed
	}
	if err := tx.QueryRow(ctx, `insert into public.devices (user_id, name, platform) values ($1, $2, 'koreader')
		returning id::text`, user, name).Scan(&r.DeviceID); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23514" {
			return r, ErrInvalid
		}
		return r, translate(err)
	}
	if err := tx.QueryRow(ctx, `insert into public.koreader_credentials (user_id, device_id, username, key_hash)
		select $1, $2, username || '_' || $3, $4 from public.profiles where id = $1
		returning username`, user, r.DeviceID, suffix, keyHash).Scan(&r.Username); err != nil {
		return r, translate(err)
	}
	r.Name, r.LastSeen = name, time.Now().UTC()
	return r, translate(tx.Commit(ctx))
}

// Readers lists a member's working e-reader logins.
func (s *Store) Readers(ctx context.Context, user string) ([]Reader, error) {
	rows, err := s.pool.Query(ctx, `select c.device_id::text, d.name, c.username, d.last_seen_at
		from public.koreader_credentials c join public.devices d on d.id = c.device_id
		where c.user_id = $1 and c.revoked_at is null order by d.name`, user)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Reader])
}

// RemoveReader ends a login.
func (s *Store) RemoveReader(ctx context.Context, user, device string) error {
	tag, err := s.pool.Exec(ctx, `update public.koreader_credentials set revoked_at = now()
		where user_id = $1 and device_id::text = $2 and revoked_at is null`, user, device)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return translate(err)
}

// ReaderLogin checks an e-reader's name and key, and returns who it belongs to.
func (s *Store) ReaderLogin(ctx context.Context, username, keyHash string) (user auth.User, device string, err error) {
	var id string
	err = s.pool.QueryRow(ctx, `update public.devices d set last_seen_at = now() from public.koreader_credentials c
		where c.username = $1 and c.key_hash = $2 and c.revoked_at is null and d.id = c.device_id
		returning c.user_id::text, c.device_id::text`, username, keyHash).Scan(&id, &device)
	if err != nil {
		return user, "", translate(err)
	}
	// The login was made in a two-factor session, and these claims are only used to ask what the
	// person may read and to save their place.
	user = auth.User{ID: id, AAL: "aal2", Claims: `{"sub":"` + id + `","role":"authenticated","aal":"aal2"}`}
	return user, device, nil
}

// Place is where someone is in a document, as an e-reader tells it.
type Place struct {
	Document   string    `json:"document"`
	Progress   string    `json:"progress"`
	Percentage float64   `json:"percentage"`
	Device     string    `json:"device"`
	DeviceID   string    `json:"device_id"`
	Updated    time.Time `json:"-"`
}

// Document is the file an e-reader's document id refers to, among those the person may read.
type Document struct {
	Book, Key, Mime string
	// the person's place in the app, if any
	Percent  float64
	Recorded time.Time
}

// FindDocument returns ErrNotFound for a file this server doesn't have or the person can't read.
func (s *Store) FindDocument(ctx context.Context, u auth.User, digest string) (d Document, err error) {
	err = s.asUser(ctx, u, func(tx pgx.Tx) error {
		var percent *float64
		var recorded *time.Time
		err := tx.QueryRow(ctx, `select m.book_id::text, m.storage_key, m.mime_type, p.percent::float8, p.recorded_at
			from public.media_files m
			left join public.progress p on p.book_id = m.book_id and p.user_id = auth.uid() and p.medium = 'ebook'
			where m.koreader_digest = $1 and public.book_access(m.book_id) = 'own'
			order by p.recorded_at desc nulls last limit 1`, digest).Scan(&d.Book, &d.Key, &d.Mime, &percent, &recorded)
		if percent != nil {
			d.Percent, d.Recorded = *percent, *recorded
		}
		return err
	})
	return d, err
}

// SavedPlace is the last thing any of the person's e-readers said about a document.
func (s *Store) SavedPlace(ctx context.Context, user, document string) (p Place, err error) {
	p.Document = document
	err = s.pool.QueryRow(ctx, `select progress, percentage::float8, device, device_id, updated_at
		from public.koreader_progress where user_id = $1 and document = $2`, user, document).
		Scan(&p.Progress, &p.Percentage, &p.Device, &p.DeviceID, &p.Updated)
	return p, translate(err)
}

// SavePlace keeps an e-reader's place, and moves the app's place when the document is a book here.
func (s *Store) SavePlace(ctx context.Context, u auth.User, device string, p Place) (time.Time, error) {
	var at time.Time
	err := s.pool.QueryRow(ctx, `insert into public.koreader_progress as k
		(user_id, document, progress, percentage, device, device_id) values ($1, $2, $3, $4, $5, $6)
		on conflict (user_id, document) do update set progress = excluded.progress, percentage = excluded.percentage,
			device = excluded.device, device_id = excluded.device_id, updated_at = now()
		returning updated_at`, u.ID, p.Document, p.Progress, p.Percentage, p.Device, p.DeviceID).Scan(&at)
	if err != nil {
		return at, translate(err)
	}
	// a document id is whatever the e-reader says, so keep only so many of them
	if _, err := s.pool.Exec(ctx, `delete from public.koreader_progress where user_id = $1 and document in
		(select document from public.koreader_progress where user_id = $1 order by updated_at desc offset 2000)`, u.ID); err != nil {
		return at, translate(err)
	}
	d, err := s.FindDocument(ctx, u, p.Document)
	if errors.Is(err, ErrNotFound) {
		return at, nil
	}
	if err != nil {
		return at, err
	}
	// no locator: KOReader's positions mean nothing to the app, which follows the percentage
	return at, s.asUser(ctx, u, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `select public.save_progress($1, 'ebook', $2::numeric, $3, null, null, $4)`,
			d.Book, p.Percentage*100, at, device)
		return err
	})
}

// ---------- book details ----------

// Details are what a lookup searches with.
type Details struct {
	Title, ISBN, Author string
}

// EditableBook returns a book's details if this person may change them: its uploader or an admin.
func (s *Store) EditableBook(ctx context.Context, u auth.User, book string) (d Details, err error) {
	err = s.asUser(ctx, u, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select b.title, coalesce(b.isbn, ''), coalesce((select p.name from public.book_people bp
				join public.people p on p.id = bp.person_id where bp.book_id = b.id and bp.role = 'author' order by bp.ordinal limit 1), '')
			from public.books b where b.id::text = $1 and b.deleted_at is null and private.mfa_ok()
				and (b.owner_id = auth.uid() or private.is_staff())`, book).Scan(&d.Title, &d.ISBN, &d.Author)
	})
	return d, err
}

// NewDetails are the fields to change; empty ones are left alone.
type NewDetails struct {
	Title, Subtitle, Description, ISBN, Work string
	Authors                                  []string
}

// SetDetails writes what someone chose from a lookup. The caller has checked EditableBook.
func (s *Store) SetDetails(ctx context.Context, u auth.User, book string, n NewDetails) error {
	if len(n.Authors) > 0 {
		if err := s.asUser(ctx, u, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `select public.set_book_credits($1, p_authors => $2)`, book, n.Authors)
			return err
		}); err != nil {
			return err
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `update public.books set title = coalesce(nullif($2, ''), title),
		subtitle = coalesce(nullif($3, ''), subtitle), description = coalesce(nullif($4, ''), description),
		isbn = coalesce(nullif($5, ''), isbn) where id = $1`, book, n.Title, n.Subtitle, n.Description, n.ISBN); err != nil {
		return translate(err)
	}
	if n.Work != "" {
		if _, err := tx.Exec(ctx, `insert into public.work_external_ids (work_id, source, value)
			select work_id, 'openlibrary', $2 from public.books where id = $1 and work_id is not null
			on conflict do nothing`, book, n.Work); err != nil {
			return translate(err)
		}
	}
	return translate(tx.Commit(ctx))
}

// ---------- plugins ----------

// PluginRecord is a plugin as the admin sees it.
type PluginRecord struct {
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Digest   string `json:"code_sha256"`
	Approved bool   `json:"approved"`
	// Scopes is what a service plugin may ask this server for.
	Scopes []string `json:"scopes"`
	// BooksTo names the account that a plugin with the books scope adds to.
	BooksTo string `json:"books_to,omitempty"`
}

// PluginList lists the server's add-ons. Callers check the request is an admin's first.
func (s *Store) PluginList(ctx context.Context) ([]PluginRecord, error) {
	rows, err := s.pool.Query(ctx, `select slug, name, kind, code_sha256, approved_at is not null, scopes,
		coalesce((select p.display_name || ' (' || p.username || ')' from public.profiles p where books_to in (p.id::text, p.username)), books_to, '')
		from public.plugins where kind is not null order by slug`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[PluginRecord])
}

// ApprovePlugin approves exactly the files the admin was shown, or takes approval away.
func (s *Store) ApprovePlugin(ctx context.Context, slug, digest string, approved bool) error {
	tag, err := s.pool.Exec(ctx, `update public.plugins set approved_at = case when $3 then now() end
		where slug = $1 and kind is not null and (not $3 or code_sha256 = $2)`, slug, digest, approved)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return translate(err)
}

// PluginScopes is what approving a plugin would let it ask for.
func (s *Store) PluginScopes(ctx context.Context, slug string) (scopes []string, err error) {
	err = s.pool.QueryRow(ctx, `select scopes from public.plugins where slug = $1`, slug).Scan(&scopes)
	return scopes, translate(err)
}

// OpenWish is a wish as a service plugin sees it: the book, and never who wants it.
type OpenWish struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Author    string    `json:"author"`
	Format    string    `json:"format"`
	Formats   []string  `json:"formats"` // empty is any of them, null a wish that only has a format
	ISBN      string    `json:"isbn"`
	Year      int       `json:"year"`
	CreatedAt time.Time `json:"created_at"`
}

// OpenWishes lists every wish not yet got. Callers check that the plugin was given that scope.
func (s *Store) OpenWishes(ctx context.Context) ([]OpenWish, error) {
	rows, err := s.pool.Query(ctx, `select id::text, title, coalesce(author, ''), format::text, formats, coalesce(isbn, ''),
		coalesce(year, 0)::int, created_at from public.wishlist_items where got_at is null order by created_at limit 1000`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[OpenWish])
}

// BooksTo is the account that a service plugin's books become the books of.
func (s *Store) BooksTo(ctx context.Context, account string) (id string, err error) {
	err = s.pool.QueryRow(ctx, `select id::text from public.profiles where $1 in (id::text, username) and private.may(id, 'upload')`,
		account).Scan(&id)
	return id, translate(err)
}

// FillWishes moves wishes to the to-be-read list of whoever made them, and says how many it moved.
// The books are one book in the forms it came in. One already got is left alone.
func (s *Store) FillWishes(ctx context.Context, wishes, books []string) (filled int, err error) {
	err = s.pool.QueryRow(ctx, `select count(*) filter (where private.fill_wish(w, $2::uuid[])) from unnest($1::uuid[]) w`,
		wishes, books).Scan(&filled)
	return filled, translate(err)
}

// QueueImport asks the worker to run an importer for an admin.
func (s *Store) QueueImport(ctx context.Context, slug, by string) error {
	_, err := s.pool.Exec(ctx, `insert into public.jobs (kind, created_by, detail)
		values ('import', $1, jsonb_build_object('plugin', $2::text))`, by, slug)
	return translate(err)
}
