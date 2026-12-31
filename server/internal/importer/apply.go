package importer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Result counts what an import did.
type Result struct {
	Found, Added, Skipped int
	Problems              []string
}

var mimes = map[string]string{
	".m4b": "audio/mp4", ".m4a": "audio/mp4", ".mp4": "audio/mp4", ".mp3": "audio/mpeg", ".flac": "audio/flac",
	".epub": "application/epub+zip", ".pdf": "application/pdf", ".cbz": "application/vnd.comicbook+zip",
	".cbr": "application/vnd.comicbook-rar", ".mobi": "application/x-mobipocket-ebook", ".azw3": "application/vnd.amazon.ebook",
}

// Run imports every book not already there, so it can be run again on switch day. A problem
// with one book is reported and the rest continue.
func Run(ctx context.Context, db *pgxpool.Pool, src fs.FS, library *os.Root, owner string) (Result, error) {
	items, err := Scan(src)
	if err != nil {
		return Result{}, err
	}
	res := Result{Found: len(items)}
	for _, it := range items {
		_, added, err := one(ctx, db, src, library, owner, it, func(from, to string) error { return copyInto(src, library, from, to) }, false)
		switch {
		case ctx.Err() != nil:
			return res, ctx.Err()
		case err != nil:
			res.Problems = append(res.Problems, fmt.Sprintf("%s: %v", it.Dir, err))
		case added:
			res.Added++
		default:
			res.Skipped++
		}
	}
	return res, nil
}

type copied struct {
	src, key, kind, mime string
	ordinal              int
	size                 int64
	sum                  []byte
}

func safe(s, fallback string) string {
	s = strings.Trim(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return -1
		}
		return r
	}, s), " .")
	if r := []rune(s); len(r) > 80 {
		s = strings.TrimSpace(string(r[:80]))
	}
	if s == "" {
		return fallback
	}
	return s
}

// Take imports one book whose files are in a folder of the library itself, by moving them. A book
// that already holds exactly these files is returned instead, unless it is in the trash.
func Take(ctx context.Context, db *pgxpool.Pool, library *os.Root, folder, owner string, it Item) (books []string, added bool, err error) {
	src, err := fs.Sub(library.FS(), folder)
	if err != nil {
		return nil, false, err
	}
	return one(ctx, db, src, library, owner, it, func(from, to string) error { return library.Rename(folder+"/"+from, to) }, true)
}

// one imports a single item, using put to bring each book file to its place. Audio and ebook in one folder
// become two books of one story.
func one(ctx context.Context, db *pgxpool.Pool, src fs.FS, library *os.Root, owner string, it Item, put func(from, to string) error, again bool) (books []string, added bool, err error) {
	work := ""
	for _, set := range []struct {
		kind  string
		files []string
	}{{"audio", it.Audio}, {"ebook", it.Ebooks}} {
		if len(set.files) == 0 {
			continue
		}
		files, err := hashAll(src, set.kind, set.files)
		if err != nil {
			return books, added, err
		}
		// skipped only when a book already holds exactly these files; sharing one track isn't enough
		sums := make([][]byte, len(files))
		for i, f := range files {
			sums[i] = f.sum
		}
		var book, existing string
		err = db.QueryRow(ctx, `select b.id::text, coalesce(b.work_id::text, '') from public.books b
			join public.media_files m on m.book_id = b.id and m.kind = $2::public.file_kind
			where b.owner_id = $1 and (b.deleted_at is null or not $4) group by b.id having array_agg(m.sha256 order by m.ordinal) = $3::bytea[] limit 1`,
			owner, set.kind, sums, again).Scan(&book, &existing)
		if err == nil {
			if _, err := db.Exec(ctx, `insert into private.import_sources values ($1, $2) on conflict do nothing`, book, it.Key); err != nil {
				return books, added, err
			}
			work = existing
			books = append(books, book)
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return books, added, err
		}
		if work, book, err = add(ctx, db, src, library, owner, it, set.kind, files, work, put); err != nil {
			return books, added, err
		}
		books, added = append(books, book), true
	}
	return books, added, nil
}

func hashAll(src fs.FS, kind string, names []string) ([]copied, error) {
	out := make([]copied, 0, len(names))
	for i, name := range names {
		f, err := src.Open(name)
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		n, err := io.Copy(h, f)
		f.Close()
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, fmt.Errorf("%s is empty", path.Base(name))
		}
		out = append(out, copied{src: name, kind: kind, mime: mimes[strings.ToLower(path.Ext(name))], ordinal: i, size: n, sum: h.Sum(nil)})
	}
	return out, nil
}

func copyInto(src fs.FS, library *os.Root, from, to string) error {
	in, err := src.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := library.OpenFile(to+".part", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Close()); err != nil {
		_ = library.Remove(to + ".part")
		return err
	}
	return library.Rename(to+".part", to)
}

func add(ctx context.Context, db *pgxpool.Pool, src fs.FS, library *os.Root, owner string, it Item, kind string, files []copied, work string, put func(from, to string) error) (story, book string, err error) {
	d := it.Details
	author := "Unknown author"
	if len(d.Authors) > 0 {
		author = d.Authors[0]
	}
	parts := []string{safe(author, "Unknown author")}
	if len(d.Series) > 0 {
		name, _ := SplitSeries(d.Series[0])
		parts = append(parts, safe(name, "Series"))
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return work, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	isbn := strings.ReplaceAll(strings.ReplaceAll(d.ISBN, "-", ""), " ", "")
	if len(isbn) != 10 && len(isbn) != 13 {
		isbn = ""
	}
	asin := strings.TrimSpace(d.ASIN)
	if len(asin) != 10 {
		asin = ""
	}
	// join editions into one story: same identifier, or same title and first author
	if work == "" {
		err = tx.QueryRow(ctx, `select b.work_id::text from public.books b where b.owner_id = $1 and b.work_id is not null and (
			($2 <> '' and b.isbn = $2) or ($3 <> '' and b.asin = $3) or (
			lower(regexp_replace(b.title, '\s*[([](un)?abridged[])]', '', 'i')) = lower(regexp_replace($4, '\s*[([](un)?abridged[])]', '', 'i')) and exists (
				select 1 from public.book_people bp join public.people p on p.id = bp.person_id
				where bp.book_id = b.id and bp.role = 'author' and lower(p.name) = lower($5)))) limit 1`,
			owner, isbn, asin, d.Title, author).Scan(&work)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `insert into public.works (title) values ($1) returning id::text`, d.Title).Scan(&work)
		}
		if err != nil {
			return "", "", err
		}
	}
	var duration *int64
	if kind == "audio" && len(d.Chapters) > 0 {
		ms := int64(d.Chapters[len(d.Chapters)-1].End * 1000)
		duration = &ms
	}
	err = tx.QueryRow(ctx, `insert into public.books (work_id, owner_id, title, subtitle, description, language, duration_ms, isbn, asin, published_year)
		values ($1, $2, $3, nullif($4,''), nullif($5,''), nullif($6,''), $7, nullif($8,''), nullif($9,''), $10) returning id::text`,
		work, owner, d.Title, d.Subtitle, d.Description, d.Language, duration, isbn, asin, year(d.PublishedYear)).Scan(&book)
	if err != nil {
		return work, "", err
	}
	for role, names := range map[string][]string{"author": d.Authors, "narrator": d.Narrators} {
		for i, name := range names {
			var person string
			err := tx.QueryRow(ctx, `select id::text from public.people where lower(name) = lower($1) limit 1`, name).Scan(&person)
			if errors.Is(err, pgx.ErrNoRows) {
				err = tx.QueryRow(ctx, `insert into public.people (name) values ($1) returning id::text`, name).Scan(&person)
			}
			if err != nil {
				return work, "", err
			}
			if _, err := tx.Exec(ctx, `insert into public.book_people values ($1, $2, $3, $4) on conflict do nothing`, book, person, role, i); err != nil {
				return work, "", err
			}
		}
	}
	for _, s := range d.Series {
		name, number := SplitSeries(s)
		var series string
		err := tx.QueryRow(ctx, `select id::text from public.series where lower(name) = lower($1) limit 1`, name).Scan(&series)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `insert into public.series (name) values ($1) returning id::text`, name).Scan(&series)
		}
		if err != nil {
			return work, "", err
		}
		if _, err := tx.Exec(ctx, `insert into public.book_series values ($1, $2, $3) on conflict do nothing`, book, series, number); err != nil {
			return work, "", err
		}
	}
	if kind == "audio" {
		for i, c := range d.Chapters {
			if c.End > c.Start {
				if _, err := tx.Exec(ctx, `insert into public.chapters values ($1, $2, $3, $4, $5)`,
					book, i, c.Title, int64(c.Start*1000), int64(c.End*1000)); err != nil {
					return work, "", err
				}
			}
		}
	}

	// the folder carries the book's id, so moving it by hand keeps the link
	dir := path.Join(append(parts, safe(d.Title, "Book")+" ("+book[:8]+")")...)
	if err := library.MkdirAll(dir, 0o750); err != nil {
		return work, "", err
	}
	done := false
	defer func() {
		if !done {
			_ = library.RemoveAll(dir)
		}
	}()
	used := map[string]bool{}
	for _, f := range files {
		name := safe(path.Base(f.src), fmt.Sprintf("file%d", f.ordinal))
		if used[strings.ToLower(name)] { // same name in two disc folders
			name = fmt.Sprintf("%03d %s", f.ordinal+1, name)
		}
		used[strings.ToLower(name)] = true
		key := dir + "/" + name
		if err := put(f.src, key); err != nil {
			return work, "", err
		}
		if _, err := tx.Exec(ctx, `insert into public.media_files (book_id, kind, ordinal, storage_key, mime_type, size_bytes, sha256)
			values ($1, $2, $3, $4, $5, $6, $7)`, book, f.kind, f.ordinal, key, f.mime, f.size, f.sum); err != nil {
			return work, "", err
		}
	}
	if it.Cover != "" {
		key := dir + "/cover" + strings.ToLower(path.Ext(it.Cover))
		info, err := fs.Stat(src, it.Cover)
		if err == nil && info.Size() > 0 && copyInto(src, library, it.Cover, key) == nil {
			if _, err := tx.Exec(ctx, `insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes)
				values ($1, 'cover', $2, $3, $4)`, book, key, "image/"+strings.TrimPrefix(strings.Replace(path.Ext(key), "jpg", "jpeg", 1), "."), info.Size()); err != nil {
				return work, "", err
			}
		}
	}
	meta, _ := json.MarshalIndent(map[string]any{"percolate_id": book, "title": d.Title, "authors": d.Authors,
		"narrators": d.Narrators, "series": d.Series, "isbn": isbn, "asin": asin, "chapters": d.Chapters}, "", "  ")
	if err := library.WriteFile(dir+"/metadata.json", meta, 0o640); err != nil {
		return work, "", err
	}
	if _, err := tx.Exec(ctx, `insert into private.import_sources values ($1, $2)`, book, it.Key); err != nil {
		return work, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return work, "", err
	}
	done = true
	return work, book, nil
}
