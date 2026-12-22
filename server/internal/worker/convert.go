package worker

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/convert"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/koreader"
)

const (
	cbrMime = "application/vnd.comicbook-rar"
	cbzMime = "application/vnd.comicbook+zip"
)

// Convert turns one comic file into a CBZ. Files already readable are left alone. The uploaded
// file stays on disk until its book is deleted.
func (w *Worker) Convert(ctx context.Context, file string) error {
	w.converting.Lock() // one at a time: it is heavy work, and two must not write one file
	defer w.converting.Unlock()
	var key, mime string
	err := w.DB.QueryRow(ctx, `select storage_key, mime_type from public.media_files where id::text = $1`, file).Scan(&key, &mime)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && mime != cbrMime {
		return nil
	}
	if err != nil {
		return err
	}
	err = w.toCBZ(ctx, key)
	if err != nil && ctx.Err() == nil {
		// remembered, so a broken file isn't tried every night
		if _, dbErr := w.DB.Exec(ctx, `update public.media_files set convert_error = $2 where storage_key = $1`, key, err.Error()); dbErr != nil {
			return dbErr
		}
	}
	return err
}

func (w *Worker) toCBZ(ctx context.Context, key string) (err error) {
	src, err := w.Library.Open(key)
	if err != nil {
		return errors.New("the file is missing")
	}
	defer src.Close()
	target := strings.TrimSuffix(key, path.Ext(key)) + ".cbz"
	if _, err := w.Library.Stat(target); err == nil {
		target = strings.TrimSuffix(key, path.Ext(key)) + " (converted).cbz"
	}
	part := target + ".part"
	out, err := w.Library.OpenFile(part, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	defer func() {
		out.Close()
		if err != nil {
			_ = w.Library.Remove(part)
		}
	}()
	// some files named .cbr are already ZIP archives
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if _, zipErr := zip.NewReader(src, info.Size()); zipErr == nil {
		if _, err := io.Copy(out, src); err != nil {
			return err
		}
	} else if err := convert.CBZ(out, src); err != nil {
		return err
	}
	size, err := out.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(out, 0, size)); err != nil {
		return err
	}
	digest, err := koreader.Digest(out)
	if err != nil {
		return err
	}
	if err := w.Library.Rename(part, target); err != nil {
		return err
	}
	// every entry that shares the file moves with it
	_, err = w.DB.Exec(ctx, `update public.media_files set storage_key = $2, mime_type = $3, size_bytes = $4, sha256 = $5,
		koreader_digest = $6, original_key = $1, convert_error = null where storage_key = $1`,
		key, target, cbzMime, size, h.Sum(nil), digest)
	if err != nil {
		_ = w.Library.Remove(target)
	}
	return err
}

// convertAll is the nightly and on-demand batch.
func (w *Worker) convertAll(ctx context.Context) (map[string]any, error) {
	rows, err := w.DB.Query(ctx, `select distinct on (storage_key) id::text from public.media_files where mime_type = $1`, cbrMime)
	if err != nil {
		return nil, err
	}
	files, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	converted := 0
	var failed []string
	for _, id := range files {
		if err := w.Convert(ctx, id); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			failed = append(failed, id)
		} else {
			converted++
		}
	}
	detail := map[string]any{"converted": converted, "failed": failed}
	if len(failed) > 0 {
		return detail, fmt.Errorf("%d files could not be converted", len(failed))
	}
	return detail, nil
}

// nightly queues the work that belongs in the quiet hours.
func (w *Worker) nightly(ctx context.Context, now time.Time) error {
	if now.Hour() != w.NightHour {
		return nil
	}
	_, err := w.DB.Exec(ctx, `insert into public.jobs (kind) select 'convert'
		where exists (select 1 from public.media_files where mime_type = $1 and convert_error is null)
		and not exists (select 1 from public.jobs where kind = 'convert' and created_at > now() - interval '20 hours')`, cbrMime)
	return err
}

// fingerprint records KOReader's id for ebooks that don't have it, so an e-reader's place can be
// matched to a book. An unreadable file gets an empty one and isn't tried again.
func (w *Worker) fingerprint(ctx context.Context) error {
	rows, err := w.DB.Query(ctx, `select id::text, storage_key from public.media_files
		where kind = 'ebook' and koreader_digest is null limit 100`)
	if err != nil {
		return err
	}
	type f struct{ ID, Key string }
	files, err := pgx.CollectRows(rows, pgx.RowToStructByPos[f])
	if err != nil {
		return err
	}
	for _, file := range files {
		digest := ""
		if src, err := w.Library.Open(file.Key); err == nil {
			digest, _ = koreader.Digest(src)
			src.Close()
		}
		if _, err := w.DB.Exec(ctx, `update public.media_files set koreader_digest = $2 where id = $1`, file.ID, digest); err != nil {
			return err
		}
	}
	return nil
}
