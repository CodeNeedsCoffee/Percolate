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
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
)

func main() {
	if err := run(); err != nil {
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
