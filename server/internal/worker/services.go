package worker

import (
	"context"
	"log/slog"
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
	return w.nightly(ctx, time.Now())
}
