package importer

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ABS reads an Audiobookshelf server with an admin's key. It only ever makes GET requests.
type ABS struct {
	URL, Token string
	Client     *http.Client
}

func (a ABS) get(ctx context.Context, p string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(a.URL, "/")+p, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.Token)
	client := a.Client
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Audiobookshelf answered %d for %s", res.StatusCode, strings.SplitN(p, "?", 2)[0])
	}
	return json.NewDecoder(res.Body).Decode(into)
}

// Usernames lists who is on the server, which also shows the address and key work.
func (a ABS) Usernames(ctx context.Context) ([]string, error) {
	var users struct {
		Users []absUser `json:"users"`
	}
	if err := a.get(ctx, "/api/users", &users); err != nil {
		return nil, err
	}
	names := make([]string, len(users.Users))
	for i, u := range users.Users {
		names[i] = u.Username
	}
	return names, nil
}

type absProgress struct {
	ItemID      string  `json:"libraryItemId"`
	EpisodeID   *string `json:"episodeId"`
	Progress    float64 `json:"progress"`
	CurrentTime float64 `json:"currentTime"`
	Duration    float64 `json:"duration"`
	IsFinished  bool    `json:"isFinished"`
	EbookPlace  string  `json:"ebookLocation"`
	Ebook       float64 `json:"ebookProgress"`
	LastUpdate  int64   `json:"lastUpdate"`
	FinishedAt  int64   `json:"finishedAt"`
}

type absBookmark struct {
	ItemID string  `json:"libraryItemId"`
	Title  string  `json:"title"`
	Time   float64 `json:"time"`
}

type absSession struct {
	ID        string  `json:"id"`
	ItemID    string  `json:"libraryItemId"`
	Listened  float64 `json:"timeListening"`
	StartedAt int64   `json:"startedAt"`
	Title     string  `json:"displayTitle"`
}

// ProgressReport counts what was found and what was written. It holds no names of books.
type ProgressReport struct {
	Users, UsersMatched                                int
	Progress, ProgressFound                            int // entries, and those whose book was imported
	Bookmarks, BookmarksFound, Sessions, SessionsFound int
	Collections, CollectionBooks, Written              int
	Covers                                             int // pictures fetched for books without one
	UnmatchedUsers                                     []string
	NewAccounts                                        []string // made, or in a dry run to be made
	Failed                                             []string // people not moved, with why
}

type target struct{ audio, ebook string }

type absUser struct {
	ID, Username, Email string
	Active              *bool `json:"isActive"`
}

// Progress copies listening progress, bookmarks, history and collections, and the covers of
// books that have none into library. names maps an
// Audiobookshelf username to a Percolate one where they differ; with maker, people who have an
// email address and no account are given one; owner receives the collections.
// Each person is saved on their own, so one who fails doesn't hold back the rest; they are
// listed in Failed. With dryRun nothing is kept. Running it again only moves progress forward.
func Progress(ctx context.Context, db *pgxpool.Pool, library *os.Root, abs ABS, owner string, names map[string]string, maker Accounts, dryRun bool) (rep ProgressReport, err error) {
	books, collections, err := matchItems(ctx, db, abs, owner)
	if err != nil {
		return rep, err
	}
	if err := moveCovers(ctx, db, library, abs, books, dryRun, &rep); err != nil {
		return rep, err
	}
	titles, err := audioTitles(ctx, db, owner)
	if err != nil {
		return rep, err
	}
	var users struct {
		Users []absUser `json:"users"`
	}
	if err := abs.get(ctx, "/api/users", &users); err != nil {
		return rep, err
	}
	seen := map[string]bool{}
	for _, u := range users.Users {
		before := rep
		var err error
		// two people can't share one sign-in, and their places would run together
		if email := strings.ToLower(strings.TrimSpace(u.Email)); maker != nil && email != "" && seen[email] {
			err = errors.New("another person here has the same email address")
		} else {
			seen[email] = true
			var user string
			if user, err = member(ctx, db, maker, u, names[u.Username], dryRun, &rep); err == nil {
				err = moveUser(ctx, db, abs, u, user, books, titles, dryRun, &rep)
			}
		}
		if ctx.Err() != nil {
			return rep, ctx.Err()
		}
		if err != nil {
			made := rep.NewAccounts
			rep = before // none of theirs was kept
			rep.NewAccounts = made
			rep.Failed = append(rep.Failed, fmt.Sprintf("%s: %v", u.Username, err))
		}
		rep.Users++
	}
	return rep, moveCollections(ctx, db, owner, collections, books, dryRun, &rep)
}

// moveUser reads one person from Audiobookshelf, then writes all of theirs in one go.
func moveUser(ctx context.Context, db *pgxpool.Pool, abs ABS, u absUser, user string, books map[string]target, titles map[string]string, dryRun bool, rep *ProgressReport) error {
	var full struct {
		Progress  []absProgress `json:"mediaProgress"`
		Bookmarks []absBookmark `json:"bookmarks"`
	}
	if err := abs.get(ctx, "/api/users/"+url.PathEscape(u.ID), &full); err != nil {
		return err
	}
	switch {
	case user != "":
		rep.UsersMatched++
	case !slices.Contains(rep.NewAccounts, u.Username):
		rep.UnmatchedUsers = append(rep.UnmatchedUsers, u.Username)
	}
	batch := &pgx.Batch{}
	written := 0
	queue := func(sql string, args ...any) {
		batch.Queue(sql, args...).Exec(func(tag pgconn.CommandTag) error {
			written += int(tag.RowsAffected())
			return nil
		})
	}
	for _, p := range full.Progress {
		if p.EpisodeID != nil && *p.EpisodeID != "" {
			continue // podcasts are not part of the first version
		}
		rep.Progress++
		t, ok := books[p.ItemID]
		if !ok {
			continue
		}
		rep.ProgressFound++
		if user != "" {
			queueProgress(queue, user, t, p)
		}
	}
	for _, b := range full.Bookmarks {
		rep.Bookmarks++
		t, ok := books[b.ItemID]
		if !ok || t.audio == "" {
			continue
		}
		rep.BookmarksFound++
		if user != "" {
			queue(`insert into public.bookmarks (user_id, book_id, position_ms, note)
				select $1, $2, $3, $4 where not exists (select 1 from public.bookmarks
				  where user_id = $1 and book_id = $2 and position_ms = $3)`, user, t.audio, int64(b.Time*1000), b.Title)
		}
	}
	for page := 0; ; page++ {
		var s struct {
			Pages    int          `json:"numPages"`
			Sessions []absSession `json:"sessions"`
		}
		if err := abs.get(ctx, fmt.Sprintf("/api/users/%s/listening-sessions?itemsPerPage=200&page=%d", url.PathEscape(u.ID), page), &s); err != nil {
			return err
		}
		for _, x := range s.Sessions {
			rep.Sessions++
			t, ok := books[x.ItemID]
			if !ok || t.audio == "" {
				// a book removed from Audiobookshelf and added again leaves its old
				// listening pointing nowhere; the name is all that is left of it
				t.audio = titles[titleKey(x.Title)]
			}
			if t.audio == "" {
				continue
			}
			rep.SessionsFound++
			ms := int64(x.Listened * 1000)
			if user == "" || ms <= 0 || ms > 86_400_000 {
				continue
			}
			queue(`insert into public.listening_sessions (id, user_id, book_id, started_at, listened_ms)
				values ($1, $2, $3, $4, $5) on conflict (id) do nothing`, sessionID(x.ID), user, t.audio, time.UnixMilli(x.StartedAt), ms)
		}
		if page+1 >= s.Pages {
			break
		}
	}
	if batch.Len() == 0 {
		return nil
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	rep.Written += written
	if dryRun {
		return nil // the deferred rollback discards everything
	}
	return tx.Commit(ctx)
}

// moveCollections gives the owner the server's collections.
func moveCollections(ctx context.Context, db *pgxpool.Pool, owner string, collections map[string][]string, books map[string]target, dryRun bool, rep *ProgressReport) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for name, ids := range collections {
		var list string
		// a playlist called "To be read" becomes the person's list of that name
		kind := "shelf"
		if strings.EqualFold(strings.TrimSpace(name), "to be read") {
			kind = "tbr"
		}
		err := tx.QueryRow(ctx, `select id::text from public.playlists where user_id = $1
			and (($3 = 'tbr' and kind = 'tbr') or ($3 = 'shelf' and name = $2))`, owner, name, kind).Scan(&list)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `insert into public.playlists (user_id, name, kind) values ($1, $2, $3) returning id::text`,
				owner, name, kind).Scan(&list)
		}
		if err != nil {
			return err
		}
		rep.Collections++
		for i, id := range ids {
			t, ok := books[id]
			if !ok {
				continue
			}
			book := t.audio
			if book == "" {
				book = t.ebook
			}
			if _, err := tx.Exec(ctx, `insert into public.playlist_items values ($1, $2, $3) on conflict do nothing`, list, book, i); err != nil {
				return err
			}
			rep.CollectionBooks++
		}
	}
	if dryRun {
		return nil
	}
	return tx.Commit(ctx)
}

// sessionID keeps Audiobookshelf's UUIDs and turns the other ids that players make up (such as
// "steeped-123-0") into a stable one, so running the import again does not count them twice.
func sessionID(id string) string {
	var u pgtype.UUID
	if u.Scan(id) == nil {
		return id
	}
	sum := md5.Sum([]byte(id))
	return hex.EncodeToString(sum[:])
}

func queueProgress(queue func(string, ...any), user string, t target, p absProgress) {
	at := time.UnixMilli(p.LastUpdate)
	var finished *time.Time
	if p.IsFinished {
		f := at
		if p.FinishedAt > 0 {
			f = time.UnixMilli(p.FinishedAt)
		}
		finished = &f
	}
	put := func(book, medium string, percent float64, position *int64, locator *string) {
		queue(`insert into public.progress as p
			(user_id, book_id, medium, position_ms, locator, percent, recorded_at, finished_at)
			values ($1, $2, $3, $4, $5, $6, $7, $8)
			on conflict (user_id, book_id, medium) do update set position_ms = excluded.position_ms,
			  locator = excluded.locator, percent = excluded.percent, recorded_at = excluded.recorded_at,
			  finished_at = coalesce(p.finished_at, excluded.finished_at), updated_at = now()
			where p.recorded_at < excluded.recorded_at
			  or (p.recorded_at = excluded.recorded_at and p.percent = 0 and excluded.percent > 0)`,
			user, book, medium, position, locator, min(max(percent, 0), 100), at, finished)
	}
	if t.audio != "" && (p.CurrentTime > 0 || p.IsFinished && p.Ebook == 0) {
		ms := int64(p.CurrentTime * 1000)
		done := p.Progress
		// some entries have a place but no share of the book worked out
		if done == 0 && p.Duration > 0 {
			done = p.CurrentTime / p.Duration
		}
		percent := done * 100
		if p.IsFinished {
			percent = 100
		}
		put(t.audio, "audio", percent, &ms, nil)
	}
	if t.ebook != "" && (p.Ebook > 0 || p.IsFinished) {
		percent := p.Ebook * 100
		if p.IsFinished {
			percent = 100
		}
		var place *string
		if p.EbookPlace != "" {
			place = &p.EbookPlace
		}
		put(t.ebook, "ebook", percent, nil, place)
	}
}

// titleKey is a title reduced to what two copies of a book share.
func titleKey(title string) string {
	title = strings.ReplaceAll(strings.ToLower(title), "(unabridged)", "")
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, title)
}

// audioTitles finds the owner's audiobooks by title, leaving out any title two of them share.
func audioTitles(ctx context.Context, db *pgxpool.Pool, owner string) (map[string]string, error) {
	rows, err := db.Query(ctx, `select distinct b.id::text, b.title from public.books b
		join public.media_files m on m.book_id = b.id and m.kind = 'audio'
		where b.owner_id = $1 and b.deleted_at is null`, owner)
	if err != nil {
		return nil, err
	}
	titles, shared := map[string]string{}, map[string]bool{}
	var book, title string
	if _, err := pgx.ForEachRow(rows, []any{&book, &title}, func() error {
		k := titleKey(title)
		if _, ok := titles[k]; ok {
			shared[k] = true
		}
		titles[k] = book
		return nil
	}); err != nil {
		return nil, err
	}
	for k := range shared {
		delete(titles, k)
	}
	delete(titles, "")
	return titles, nil
}

// matchItems links Audiobookshelf item ids to imported books by their folder, and reads
// collections.
func matchItems(ctx context.Context, db *pgxpool.Pool, abs ABS, owner string) (map[string]target, map[string][]string, error) {
	rows, err := db.Query(ctx, `select s.path, s.book_id::text, m.kind::text from private.import_sources s
		join public.books b on b.id = s.book_id
		join public.media_files m on m.book_id = b.id and m.kind <> 'cover' and m.ordinal = 0 where b.owner_id = $1`, owner)
	if err != nil {
		return nil, nil, err
	}
	sources := map[string]target{}
	var p, book, kind string
	if _, err := pgx.ForEachRow(rows, []any{&p, &book, &kind}, func() error {
		t := sources[p]
		if kind == "audio" {
			t.audio = book
		} else {
			t.ebook = book
		}
		sources[p] = t
		return nil
	}); err != nil {
		return nil, nil, err
	}
	// imported books by each folder above them, short of the library itself
	under := map[string][]target{}
	for p, t := range sources {
		for d := path.Dir(p); strings.Contains(d, "/"); d = path.Dir(d) {
			under[d] = append(under[d], t)
		}
	}
	var libs struct {
		Libraries []struct{ ID, MediaType string } `json:"libraries"`
	}
	if err := abs.get(ctx, "/api/libraries", &libs); err != nil {
		return nil, nil, err
	}
	books, collections := map[string]target{}, map[string][]string{}
	for _, l := range libs.Libraries {
		if l.MediaType == "podcast" {
			continue
		}
		var items struct {
			Results []struct{ ID, Path string } `json:"results"`
		}
		if err := abs.get(ctx, "/api/libraries/"+url.PathEscape(l.ID)+"/items?limit=0", &items); err != nil {
			return nil, nil, err
		}
		for _, it := range items.Results {
			// the longest imported path that ends the server's path
			for rest := strings.Trim(it.Path, "/"); rest != ""; {
				if t, ok := sources[rest]; ok {
					books[it.ID] = t
					break
				}
				// only where nothing else is below, so it can't be taken for another
				if t := under[rest]; len(t) == 1 {
					books[it.ID] = t[0]
					break
				}
				_, after, found := strings.Cut(rest, "/")
				if !found {
					break
				}
				rest = after
			}
		}
		var cols struct {
			Results []struct {
				Name  string
				Books []struct{ ID string }
			} `json:"results"`
		}
		if err := abs.get(ctx, "/api/libraries/"+url.PathEscape(l.ID)+"/collections?limit=0", &cols); err != nil {
			return nil, nil, err
		}
		for _, c := range cols.Results {
			for _, b := range c.Books {
				collections[c.Name] = append(collections[c.Name], b.ID)
			}
		}
	}
	return books, collections, nil
}
