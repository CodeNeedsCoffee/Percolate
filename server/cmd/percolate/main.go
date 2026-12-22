// Command percolate runs the server.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/httpapi"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/importer"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/migrate"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
	"github.com/CodeNeedsCoffee/Percolate/server/migrations"
)

func main() {
	command := run
	if len(os.Args) > 1 {
		command = func() error { return runImport(os.Args[1:]) }
	}
	if err := command(); err != nil {
		slog.Error("stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	c, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := store.Open(ctx, c.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	applied, err := migrate.Run(ctx, db.Pool(), migrations.FS)
	if err != nil {
		return fmt.Errorf("database update failed: %w", err)
	}
	if len(applied) > 0 {
		slog.Info("database updated", "changes", len(applied))
	}
	library, err := os.OpenRoot(c.LibraryDir) // nothing outside it can be opened
	if err != nil {
		return err
	}
	defer library.Close()
	handler := httpapi.New(c, db, auth.New(c.SupabaseURL, c.JWTSecret), library)
	// no overall write timeout: long downloads and streams are normal
	srv := &http.Server{Addr: c.Listen, Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	slog.Info("listening", "address", c.Listen, "version", httpapi.Version)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// runImport handles:
//
//	percolate import <library folder to read> <owner user id>
//	percolate import-progress <owner user id> [--dry-run] [old-name=new-name ...]
//
// import-progress reads the Audiobookshelf address and key from ABS_URL and ABS_TOKEN.
func runImport(args []string) error {
	usage := errors.New("usage: percolate import <folder> <owner id> | percolate import-progress <owner id> [--dry-run] [abs-name=percolate-name ...]")
	if len(args) < 2 || (args[0] != "import" && args[0] != "import-progress") {
		return usage
	}
	c, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := store.Open(ctx, c.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()

	if args[0] == "import-progress" {
		abs := importer.ABS{URL: os.Getenv("ABS_URL"), Token: os.Getenv("ABS_TOKEN")}
		if abs.URL == "" || abs.Token == "" {
			return errors.New("set ABS_URL and ABS_TOKEN")
		}
		names, dry := map[string]string{}, false
		for _, a := range args[2:] {
			if a == "--dry-run" {
				dry = true
			} else if old, new, ok := strings.Cut(a, "="); ok {
				names[old] = new
			} else {
				return usage
			}
		}
		rep, err := importer.Progress(ctx, db.Pool(), abs, args[1], names, dry)
		if err != nil {
			return err
		}
		slog.Info("progress import finished", "dry_run", dry, "users", rep.Users, "users_matched", rep.UsersMatched,
			"progress", rep.Progress, "progress_with_book", rep.ProgressFound, "bookmarks", rep.Bookmarks,
			"bookmarks_with_book", rep.BookmarksFound, "sessions", rep.Sessions, "sessions_with_book", rep.SessionsFound,
			"collections", rep.Collections, "written", rep.Written)
		return nil
	}

	if len(args) != 3 {
		return usage
	}
	source, err := os.OpenRoot(args[1])
	if err != nil {
		return err
	}
	defer source.Close()
	library, err := os.OpenRoot(c.LibraryDir)
	if err != nil {
		return err
	}
	defer library.Close()
	res, err := importer.Run(ctx, db.Pool(), source.FS(), library, args[2])
	slog.Info("import finished", "found", res.Found, "added", res.Added, "already_there", res.Skipped, "problems", len(res.Problems))
	for _, p := range res.Problems {
		slog.Warn("not imported", "book", p)
	}
	return err
}
