package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/jackc/pgx/v5"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/importer"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/plugin"
)

// Plugins are the add-ons on this server. The zero value has none.
type Plugins struct {
	Folder string
	Runner plugin.Runner
}

// Register records what is in the plugin folder. A plugin whose files changed loses its approval.
func (w *Worker) Register(ctx context.Context) error {
	if w.Plugins.Folder == "" {
		return nil
	}
	found, problems := plugin.Discover(w.Plugins.Folder)
	for _, p := range problems {
		slog.Warn("plugin ignored", "problem", p)
	}
	slugs := []string{}
	for _, p := range found {
		slugs = append(slugs, p.Slug)
		if _, err := w.DB.Exec(ctx, `insert into public.plugins as x (slug, name, kind, code_sha256, scopes, books_to) values ($1, $2, $3, $4, $5, nullif($6, ''))
			on conflict (slug) do update set name = excluded.name, kind = excluded.kind, code_sha256 = excluded.code_sha256, scopes = excluded.scopes, books_to = excluded.books_to,
				approved_at = case when x.code_sha256 = excluded.code_sha256 then x.approved_at end`,
			p.Slug, p.Name, p.Kind, p.Digest, p.Scopes, p.BooksTo); err != nil {
			return err
		}
	}
	// one that was taken away must be approved again if it comes back
	_, err := w.DB.Exec(ctx, `update public.plugins set approved_at = null where kind is not null and not slug = any($1)`, slugs)
	return err
}

// Approved lists the plugins of a kind that an admin has approved and that haven't changed since.
func (w *Worker) Approved(ctx context.Context, kind string) ([]plugin.Plugin, error) {
	if w.Plugins.Folder == "" {
		return nil, nil
	}
	rows, err := w.DB.Query(ctx, `select slug, code_sha256 from public.plugins
		where kind = $1 and approved_at is not null order by slug`, kind)
	if err != nil {
		return nil, err
	}
	type row struct{ Slug, Digest string }
	approved, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return nil, err
	}
	var out []plugin.Plugin
	for _, a := range approved {
		p, err := plugin.Load(w.Plugins.Folder, a.Slug)
		if err == nil && p.Digest == a.Digest && p.Kind == kind {
			out = append(out, p)
		}
	}
	return out, nil
}

// RunPlugin runs one with a fresh folder of its own, removed afterwards.
func (w *Worker) RunPlugin(ctx context.Context, p plugin.Plugin, in, out any, read ...string) error {
	return runPlugin(ctx, w.Plugins.Runner, p, in, out, read...)
}

func runPlugin(ctx context.Context, r plugin.Runner, p plugin.Plugin, in, out any, read ...string) error {
	work, err := os.MkdirTemp("", "plugin-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	return r.Run(ctx, p, in, out, work, read...)
}

// copyElsewhere hands the finished, encrypted backup folder to each backup plugin.
func (w *Worker) copyElsewhere(ctx context.Context) error {
	plugins, err := w.Approved(ctx, "backup")
	if err != nil {
		return err
	}
	r := w.Plugins.Runner
	r.Hold = w.Listening // the upload freezes while somebody is streaming
	var failures []error
	for _, p := range plugins {
		if err := runPlugin(ctx, r, p, map[string]any{"event": "backup", "dir": w.BackupDir}, nil, w.BackupDir); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// importWith lets an importer plugin fetch books into an empty folder, then imports them for
// the admin who asked.
func (w *Worker) importWith(ctx context.Context, job string) (map[string]any, error) {
	var slug, owner string
	if err := w.DB.QueryRow(ctx, `select coalesce(detail ->> 'plugin', ''), coalesce(created_by::text, '') from public.jobs where id = $1`,
		job).Scan(&slug, &owner); err != nil {
		return nil, err
	}
	plugins, err := w.Approved(ctx, "import")
	if err != nil {
		return nil, err
	}
	detail := map[string]any{"plugin": slug}
	for _, p := range plugins {
		if p.Slug != slug || owner == "" {
			continue
		}
		// kept beside the library, where there is room for books
		dir := ".imports/" + job
		if err := w.Library.MkdirAll(dir, 0o750); err != nil {
			return detail, err
		}
		defer func() { _ = w.Library.RemoveAll(dir) }()
		out := w.Library.Name() + "/" + dir
		if err := w.Plugins.Runner.Run(ctx, p, map[string]any{"event": "import", "dir": out}, nil, out); err != nil {
			return detail, err
		}
		source, err := w.Library.OpenRoot(dir) // links leading outside are refused
		if err != nil {
			return detail, err
		}
		defer source.Close()
		res, err := importer.Run(ctx, w.DB, source.FS(), w.Library, owner)
		detail["found"], detail["added"], detail["already_there"], detail["problems"] = res.Found, res.Added, res.Skipped, res.Problems
		return detail, err
	}
	return detail, fmt.Errorf("there is no approved importer called %q", slug)
}
