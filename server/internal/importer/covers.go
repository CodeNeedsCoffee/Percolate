package importer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const maxCover = 5 << 20 // as large as a cover somebody sends may be

var coverExt = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}

// cover asks for an item's picture as it was saved. Audiobookshelf often keeps it apart from
// the book's folder, where copying the folder never finds it. Nil when there is none to use.
func (a ABS) cover(ctx context.Context, item string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(a.URL, "/")+"/api/items/"+url.PathEscape(item)+"/cover?raw=1", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.Token)
	client := a.Client
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, nil
	}
	art, err := io.ReadAll(io.LimitReader(res.Body, maxCover+1))
	if err != nil || len(art) > maxCover || coverExt[http.DetectContentType(art)] == "" {
		return nil, err
	}
	return art, nil
}

// moveCovers gives each matched book that has no picture the one Audiobookshelf shows for it.
func moveCovers(ctx context.Context, db *pgxpool.Pool, library *os.Root, abs ABS, books map[string]target, dryRun bool, rep *ProgressReport) error {
	for item, t := range books {
		for _, book := range []string{t.audio, t.ebook} {
			if book == "" {
				continue
			}
			var bare bool
			if err := db.QueryRow(ctx, `select exists (select 1 from public.books where id = $1 and deleted_at is null)
				and not exists (select 1 from public.media_files where book_id = $1 and kind = 'cover')`, book).Scan(&bare); err != nil {
				return err
			}
			if !bare {
				continue
			}
			art, err := abs.cover(ctx, item)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil || art == nil {
				continue // a picture is not worth stopping the move for
			}
			rep.Covers++
			if dryRun {
				continue
			}
			if err := saveCover(ctx, db, library, book, art); err != nil {
				return err
			}
		}
	}
	return nil
}

func saveCover(ctx context.Context, db *pgxpool.Pool, library *os.Root, book string, art []byte) error {
	mime := http.DetectContentType(art)
	name := make([]byte, 16)
	_, _ = rand.Read(name)
	key := ".covers/" + hex.EncodeToString(name) + coverExt[mime]
	if err := errors.Join(library.MkdirAll(".covers", 0o750), library.WriteFile(key, art, 0o640)); err != nil {
		return err
	}
	tag, err := db.Exec(ctx, `insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes)
		select $1, 'cover', $2, $3, $4 where not exists (
			select 1 from public.media_files where book_id = $1 and kind = 'cover')`, book, key, mime, len(art))
	if err != nil || tag.RowsAffected() == 0 {
		_ = library.Remove(key)
	}
	return err
}
