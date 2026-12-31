package worker

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"time"
)

// Deliver sends mail and notifications until the context ends. It runs apart from the other
// work, so that a long backup or conversion doesn't hold them up.
func (w *Worker) Deliver(ctx context.Context) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		if err := w.DeliverOnce(ctx); err != nil && ctx.Err() == nil {
			slog.Error("sending failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// DeliverOnce sends everything that is waiting.
func (w *Worker) DeliverOnce(ctx context.Context) error {
	if err := w.sendBooks(ctx); err != nil {
		return err
	}
	return w.push(ctx)
}

// upkeep is the regular work these features add.
func (w *Worker) upkeep(ctx context.Context) error {
	if err := w.Register(ctx); err != nil {
		return err
	}
	// followers hear about releases on the day; the database remembers which it has announced
	if _, err := w.DB.Exec(ctx, `select public.notify_due_releases()`); err != nil {
		return err
	}
	if err := w.fingerprint(ctx); err != nil {
		return err
	}
	if err := w.dropStaleUploads(); err != nil {
		return err
	}
	if err := w.pruneHistory(ctx); err != nil {
		return err
	}
	return w.nightly(ctx)
}

// an upload nobody has added to for this long is given up
const uploadIdle = 3 * 24 * time.Hour

// serviceBooks holds, under .uploads, what service plugins have sent of books not yet taken in.
const serviceBooks = "books"

func (w *Worker) dropStaleBooks() error {
	books, err := fs.ReadDir(w.Library.FS(), ".uploads/"+serviceBooks)
	if err != nil {
		return err
	}
	for _, b := range books {
		if info, err := b.Info(); err != nil || time.Since(info.ModTime()) < uploadIdle {
			continue
		}
		if err := w.Library.RemoveAll(".uploads/" + serviceBooks + "/" + b.Name()); err != nil {
			return err
		}
	}
	return nil
}

func (w *Worker) dropStaleUploads() error {
	entries, err := fs.ReadDir(w.Library.FS(), ".uploads")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == serviceBooks {
			if err := w.dropStaleBooks(); err != nil {
				return err
			}
			continue
		}
		id, isPart := strings.CutSuffix(e.Name(), ".part")
		if info, err := e.Info(); !isPart || err != nil || time.Since(info.ModTime()) < uploadIdle {
			continue
		}
		for _, name := range []string{".uploads/" + id + ".part", ".uploads/" + id + ".json"} {
			if err := w.Library.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// pruneHistory keeps the database small. Where someone is in a book, what they finished and
// their listening time are never touched.
func (w *Worker) pruneHistory(ctx context.Context) error {
	for _, q := range []string{
		`delete from public.progress_history where recorded_at < now() - interval '30 days'`,
		`delete from public.jobs where status in ('done', 'failed') and created_at < now() - interval '90 days'`,
		`delete from public.notifications where created_at < now() - interval '90 days'`,
	} {
		if _, err := w.DB.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}
