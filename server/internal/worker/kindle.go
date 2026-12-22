package worker

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/mail"
)

const mailTries = 3

// kindleTypes are the ebook kinds Amazon accepts by email.
var kindleTypes = map[string]string{"application/epub+zip": ".epub", "application/pdf": ".pdf"}

// sendBooks mails the books people asked for. Members queue them with public.send_to_kindle.
func (w *Worker) sendBooks(ctx context.Context) error {
	for range 10 {
		var d struct {
			id, user, file, mime, key, title, to string
			size                                 int64
			attempts                             int
			allowed                              bool
		}
		// taking it pushes it back, so a send that dies part way is tried again later
		err := w.DB.QueryRow(ctx, `update public.ebook_deliveries set attempts = attempts + 1, next_attempt_at = now() + interval '30 minutes'
			where id = (select id from public.ebook_deliveries where status = 'queued' and next_attempt_at <= now()
				order by created_at limit 1 for update skip locked)
			returning id::text, user_id::text, file_id::text, attempts`).Scan(&d.id, &d.user, &d.file, &d.attempts)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := w.DB.QueryRow(ctx, `select m.mime_type, m.storage_key, b.title, m.size_bytes,
				coalesce((select kindle_email from public.kindle_targets where user_id = $2), '')
			from public.media_files m join public.books b on b.id = m.book_id where m.id = $1`, d.file, d.user).
			Scan(&d.mime, &d.key, &d.title, &d.size, &d.to); err != nil {
			return err
		}
		// asked again now: sharing may have ended since the book was queued
		if d.allowed, err = w.mayMail(ctx, d.user, d.file); err != nil {
			return err
		}
		send := func() (error, bool) {
			ext, ok := kindleTypes[d.mime]
			switch {
			case !w.Mail.On():
				return errors.New("this server has no email set up"), true
			case !d.allowed:
				return errors.New("you can no longer send this book"), true
			case d.to == "":
				return errors.New("add your Kindle's email address first"), true
			case !ok:
				return errors.New("Kindle takes EPUB and PDF only"), true
			case d.size > int64(w.KindleMaxMB)<<20:
				return fmt.Errorf("the book is over %d MB, too large to email; save it and use Amazon's Send to Kindle page", w.KindleMaxMB), true
			}
			f, err := w.Library.Open(d.key)
			if err != nil {
				return errors.New("the file is missing"), true
			}
			defer f.Close()
			account := mail.Account{Host: w.Mail.Host, Port: w.Mail.Port, User: w.Mail.User,
				Password: w.Mail.Password, From: w.Mail.From, Name: w.Mail.Name}
			err = account.Send(ctx, d.to, d.title, mail.Attachment{Name: fileName(d.title, d.key, ext), Mime: d.mime, Body: f})
			return err, err != nil && mail.Permanent(err)
		}
		sendErr, permanent := send()
		status, message := "sent", ""
		switch {
		case sendErr == nil:
		case permanent || d.attempts >= mailTries:
			status, message = "failed", sendErr.Error()
		default:
			status, message = "queued", sendErr.Error()
		}
		if _, err := w.DB.Exec(ctx, `update public.ebook_deliveries set status = $2, error = nullif($3, ''),
			sent_at = case when $2 = 'sent' then now() end where id = $1`, d.id, status, message); err != nil {
			return err
		}
	}
	return nil
}

func (w *Worker) mayMail(ctx context.Context, user, file string) (ok bool, err error) {
	err = w.asMember(ctx, user, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select exists (select 1 from public.media_files m join public.books b on b.id = m.book_id
			where m.id = $1 and public.book_access(b.id) = 'own' and (b.owner_id = auth.uid() or b.kindle_allowed))`, file).Scan(&ok)
	})
	return ok, err
}

// asMember asks the database a question as a member who isn't making a request right now.
func (w *Worker) asMember(ctx context.Context, user string, f func(pgx.Tx) error) error {
	tx, err := w.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// aal2: they passed the second factor when they asked for this
	if _, err := tx.Exec(ctx, `select set_config('request.jwt.claims',
		json_build_object('sub', $1::text, 'role', 'authenticated', 'aal', 'aal2')::text, true)`, user); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `set local role authenticated`); err != nil {
		return err
	}
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// fileName makes a harmless attachment name from the book's title.
func fileName(title, key, ext string) string {
	name := strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || strings.ContainsRune(`/\:*?"<>|`, r) {
			return -1
		}
		return r
	}, title)
	if r := []rune(strings.Trim(name, " .")); len(r) > 100 {
		name = string(r[:100])
	}
	if name = strings.Trim(name, " ."); name == "" {
		name = strings.TrimSuffix(path.Base(key), path.Ext(key))
	}
	return name + ext
}
