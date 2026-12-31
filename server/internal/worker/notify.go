package worker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/push"
)

type notice struct {
	ID      int64
	User    string
	Event   string
	Data    map[string]any
	Created time.Time
	Choices []string // the kinds the person asked to be pushed
	Admin   bool
}

// push sends new notifications to phones, and hands admins' ones to notification plugins.
// People choose kinds by the first word of the event, such as "friend" or "release"; nothing is
// pushed until they do.
func (w *Worker) push(ctx context.Context) error {
	plugins, err := w.Approved(ctx, "notify")
	if err != nil {
		return err
	}
	if w.Push == nil && len(plugins) == 0 {
		return nil
	}
	// marked first: a notification lost to a crash is better than one repeated. Anything older
	// than a day is no longer news.
	rows, err := w.DB.Query(ctx, `with taken as (
			update public.notifications set pushed_at = now() where id in (select id from public.notifications
				where pushed_at is null and created_at > now() - interval '24 hours' order by id limit 50 for update skip locked)
			returning id, user_id, event, data, created_at)
		select t.id, t.user_id::text, t.event, t.data, t.created_at,
			coalesce((select notify from public.preferences p where p.user_id = t.user_id), '{}'),
			exists (select 1 from private.staff s where s.user_id = t.user_id)
		from taken t order by t.id`)
	if err != nil {
		return err
	}
	notices, err := pgx.CollectRows(rows, pgx.RowToStructByPos[notice])
	if err != nil {
		return err
	}
	told := map[string]bool{}
	for _, n := range notices {
		kind, _, _ := strings.Cut(n.Event, ".")
		for _, chosen := range n.Choices {
			if chosen == kind && w.Push != nil {
				if err := w.pushTo(ctx, n); err != nil {
					slog.Warn("push failed", "error", err)
				}
				break
			}
		}
		// plugins reach places outside the server, so they only hear what admins are told, once
		key := n.Event + n.Created.String()
		if !n.Admin || told[key] {
			continue
		}
		told[key] = true
		for _, p := range plugins {
			in := map[string]any{"event": "notify", "notice": map[string]any{"event": n.Event, "data": n.Data,
				"text": text(n.Event, n.Data), "created_at": n.Created}}
			if err := w.RunPlugin(ctx, p, in, nil); err != nil {
				slog.Warn("notification plugin failed", "error", err)
			}
		}
	}
	return nil
}

func (w *Worker) pushTo(ctx context.Context, n notice) error {
	rows, err := w.DB.Query(ctx, `select token from public.push_tokens where user_id = $1`, n.User)
	if err != nil {
		return err
	}
	tokens, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	data := map[string]string{"event": n.Event}
	for k, v := range n.Data {
		if s, ok := v.(string); ok {
			data[k] = s
		} else if raw, err := json.Marshal(v); err == nil {
			data[k] = string(raw)
		}
	}
	var failures []error
	for _, token := range tokens {
		err := w.Push.Send(ctx, token, push.Message{Title: "Percolate", Body: text(n.Event, n.Data), Data: data})
		if errors.Is(err, push.ErrGone) {
			_, err = w.DB.Exec(ctx, `delete from public.push_tokens where token = $1`, token)
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// text is the line shown on a lock screen. It names people and circles, never what someone wrote.
func text(event string, data map[string]any) string {
	get := func(key, fallback string) string {
		if s, _ := data[key].(string); s != "" {
			return s
		}
		return fallback
	}
	name, title := get("name", "Someone"), get("title", "a book")
	switch event {
	case "friend.request":
		return name + " wants to be friends"
	case "friend.accepted":
		return name + " accepted your friend request"
	case "jam.invite":
		return name + " invited you to listen together"
	case "circle.invite":
		return name + " invited you to " + get("circle", "a circle")
	case "circle.joined":
		return name + " joined " + get("circle", "your circle")
	case "circle.share":
		return "Share how far you are in " + title + " with " + get("circle", "your circle")
	case "tandem.invite":
		return name + " invited you to read " + title + " together"
	case "checkpoint.added":
		return "New checkpoint in " + get("circle", "your circle")
	case "release.announced":
		return "Announced: " + title
	case "release.out":
		return "Out now: " + title
	case "wish.filled":
		return "From your wish list: " + title + " is here"
	case "server.down":
		return "Your server has stopped answering"
	case "rating.suggested":
		return "Someone suggested a rating for your book"
	}
	return "You have a new notification"
}
