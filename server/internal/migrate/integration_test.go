//go:build integration

package migrate

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/CodeNeedsCoffee/Percolate/server/migrations"
)

// The database for this test is empty apart from what Supabase provides.
func TestRunFromEmpty(t *testing.T) {
	url := os.Getenv("PERCOLATE_EMPTY_DATABASE")
	if url == "" {
		t.Skip("no empty database")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first, err := Run(ctx, db, migrations.FS)
	if err != nil || len(first) < 19 {
		t.Fatalf("applied %d: %v", len(first), err)
	}
	again, err := Run(ctx, db, migrations.FS)
	if err != nil || len(again) != 0 {
		t.Fatalf("second run applied %v: %v", again, err)
	}
}
