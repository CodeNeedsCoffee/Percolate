// Command percolate runs the server.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/httpapi"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/importer"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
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

// runImport handles: percolate import <audiobookshelf-folder> <owner-user-id>
func runImport(args []string) error {
	if len(args) != 3 || args[0] != "import" {
		return errors.New("usage: percolate import <library folder to read> <owner user id>")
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
