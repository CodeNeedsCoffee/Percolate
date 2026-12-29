// Command percolate runs the server.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/accounts"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/httpapi"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/importer"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/logring"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/migrate"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/plugin"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/push"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/worker"
	"github.com/CodeNeedsCoffee/Percolate/server/migrations"
)

func main() {
	// warnings and errors are also kept for the admin page
	slog.SetDefault(slog.New(logring.Handler{Handler: slog.NewTextHandler(os.Stderr, nil)}))
	command := run
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "plugin-exec": // only the server runs this, to confine a plugin before starting it
			command = func() error { return plugin.Enter(os.Args[2:]) }
		case "create-admin":
			command = func() error { return createAdmin(os.Args[2:]) }
		case "decrypt-backup":
			command = func() error { return decrypt(os.Args[2:]) }
		case "restore-books":
			command = func() error { return restoreBooks(os.Args[2:]) }
		case "restore-database":
			command = func() error { return restoreDatabase(os.Args[2:]) }
		case "backup-database": // run by the deploy script before an update changes the database
			command = func() error { return backupDatabase(os.Args[2:]) }
		case "healthcheck":
			command = healthcheck
		default:
			command = func() error { return runImport(os.Args[1:]) }
		}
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
	// where the database calls the server-down function when this server goes quiet
	if _, err := db.Pool().Exec(ctx, `insert into private.project (url) values ($1)
		on conflict (only_row) do update set url = excluded.url`, c.SupabaseURL); err != nil {
		return fmt.Errorf("database update failed: %w", err)
	}
	library, err := os.OpenRoot(c.LibraryDir) // nothing outside it can be opened
	if err != nil {
		return err
	}
	defer library.Close()
	bg, err := newWorker(c, db, library)
	if err != nil {
		return err
	}
	handler := httpapi.New(c, db, auth.New(c.SupabaseURL, c.JWTSecret), library, accounts.New(c.AuthURL, c.ServiceKey), bg)
	go bg.Run(ctx)
	go bg.Deliver(ctx)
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

func newWorker(c config.Config, db *store.Store, library *os.Root) (*worker.Worker, error) {
	bg := &worker.Worker{DB: db.Pool(), Library: library, DatabaseURL: c.DatabaseURL, BackupDir: c.BackupDir,
		BackupKey: c.BackupKey, Hook: c.BackupHook, Mail: c.SMTP, KindleMaxMB: c.KindleMaxMB}
	if c.Firebase != "" {
		client, err := push.Open(c.Firebase)
		if err != nil {
			return nil, err
		}
		bg.Push = client
	}
	if c.PluginDir != "" {
		plugin.Protect() // plugins run as the same user and mustn't read the server's keys
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		bg.Plugins = worker.Plugins{Folder: c.PluginDir,
			Runner: plugin.Runner{Self: []string{self, "plugin-exec"}}}
		if !plugin.Confined() {
			slog.Warn("this kernel can't confine plugins: approved ones have the server's access to files")
		}
	}
	return bg, nil
}

// runImport handles:
//
//	percolate import <library folder to read> <owner user id>
//	percolate import-progress <owner user id> [--dry-run] [--create-accounts] [old-name=new-name ...]
//
// import-progress reads the Audiobookshelf address and key from ABS_URL and ABS_TOKEN.
func runImport(args []string) error {
	usage := errors.New("usage: percolate import <folder> <owner id> | percolate import-progress <owner id> [--dry-run] [--create-accounts] [abs-name=percolate-name ...]")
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
		var maker importer.Accounts
		for _, a := range args[2:] {
			if a == "--create-accounts" {
				admin := accounts.New(c.AuthURL, c.ServiceKey)
				if admin == nil {
					return errors.New("set SUPABASE_SERVICE_KEY to create accounts")
				}
				maker = admin
			} else if a == "--dry-run" {
				dry = true
			} else if old, new, ok := strings.Cut(a, "="); ok {
				names[old] = new
			} else {
				return usage
			}
		}
		library, err := os.OpenRoot(c.LibraryDir)
		if err != nil {
			return err
		}
		defer library.Close()
		rep, err := importer.Progress(ctx, db.Pool(), library, abs, args[1], names, maker, dry)
		if err != nil {
			return err
		}
		slog.Info("progress import finished", "dry_run", dry, "users", rep.Users, "users_matched", rep.UsersMatched,
			"progress", rep.Progress, "progress_with_book", rep.ProgressFound, "bookmarks", rep.Bookmarks,
			"bookmarks_with_book", rep.BookmarksFound, "sessions", rep.Sessions, "sessions_with_book", rep.SessionsFound,
			"collections", rep.Collections, "covers", rep.Covers, "written", rep.Written)
		for _, name := range rep.NewAccounts {
			made := "account created"
			if dry {
				made = "account would be created"
			}
			slog.Info(made, "name", name)
		}
		for _, name := range rep.UnmatchedUsers {
			slog.Warn("no Percolate account for this person", "name", name)
		}
		for _, why := range rep.Failed {
			slog.Error("person not moved", "why", why)
		}
		if len(rep.Failed) > 0 {
			return fmt.Errorf("%d people were not moved; run it again", len(rep.Failed))
		}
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

// createAdmin makes the first admin. The person signs in once first, so the account exists.
//
//	percolate create-admin <user id> <username> <display name>
func createAdmin(args []string) error {
	if len(args) != 3 {
		return errors.New("usage: percolate create-admin <user id from Supabase> <username> <display name>")
	}
	c, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	ctx := context.Background()
	db, err := store.Open(ctx, c.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := migrate.Run(ctx, db.Pool(), migrations.FS); err != nil {
		return err
	}
	if err := db.CreateAdmin(ctx, args[0], args[1], args[2]); err != nil {
		return err
	}
	slog.Info("admin created; set up two-factor sign-in before using admin features")
	return nil
}

// decrypt restores one backup file to standard output, using PERCOLATE_BACKUP_KEY.
func decrypt(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: percolate decrypt-backup <file> > restored")
	}
	f, err := os.Open(args[0])
	if err != nil {
		return err
	}
	defer f.Close()
	return worker.Decrypt(os.Stdout, f, os.Getenv("PERCOLATE_BACKUP_KEY"))
}

// restoreBooks puts the books of a backup folder back, using PERCOLATE_BACKUP_KEY.
//
//	percolate restore-books <backup folder> <library folder>
func restoreBooks(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: percolate restore-books <backup folder> <library folder>")
	}
	backup, err := os.OpenRoot(args[0])
	if err != nil {
		return err
	}
	defer backup.Close()
	dest, err := os.OpenRoot(args[1])
	if err != nil {
		return err
	}
	defer dest.Close()
	restored, present, err := worker.RestoreBooks(backup, dest, os.Getenv("PERCOLATE_BACKUP_KEY"))
	slog.Info("books restored", "restored", restored, "already_there", present)
	return err
}

// restoreDatabase writes the statements that load a database backup, to be given to psql.
//
//	percolate restore-database <database-….sql.enc> > restore.sql
func restoreDatabase(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: percolate restore-database <file> > restore.sql")
	}
	f, err := os.Open(args[0])
	if err != nil {
		return err
	}
	defer f.Close()
	plain, w := io.Pipe()
	go func() { w.CloseWithError(worker.Decrypt(w, f, os.Getenv("PERCOLATE_BACKUP_KEY"))) }()
	return worker.RestoreSQL(os.Stdout, plain)
}

// backupDatabase dumps the database once, without starting the server or changing anything.
// With --if-on it does so only if backups are turned on, for scripts that run unasked.
func backupDatabase(args []string) error {
	c, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	ctx := context.Background()
	w := &worker.Worker{DatabaseURL: c.DatabaseURL, BackupDir: c.BackupDir, BackupKey: c.BackupKey}
	if len(args) > 0 && args[0] == "--if-on" {
		db, err := store.Open(ctx, c.DatabaseURL)
		if err != nil {
			return err
		}
		defer db.Close()
		w.DB = db.Pool()
		on, err := w.BackupsOn(ctx)
		if err != nil {
			return err
		}
		if !on {
			slog.Info("backups are off, so the database was not backed up")
			return nil
		}
	}
	name, err := w.BackupDatabase(ctx)
	if err == nil {
		slog.Info("database backed up", "file", name)
	}
	return err
}

// healthcheck is for Docker: it fails unless the running server can reach its database.
func healthcheck() error {
	_, port, err := net.SplitHostPort(or(os.Getenv("PERCOLATE_LISTEN"), ":8440"))
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Get("http://127.0.0.1:" + port + "/api/v1/health")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("the server is not healthy: " + res.Status)
	}
	return nil
}

func or(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
