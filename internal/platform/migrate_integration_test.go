package platform

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestPostgresMigrations(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	db, err := OpenDatabase(ctx, dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer db.Close()

	const concurrentRuns = 4
	errs := make(chan error, concurrentRuns)
	for i := 0; i < concurrentRuns; i++ {
		go func() { errs <- Migrate(ctx, db) }()
	}
	for i := 0; i < concurrentRuns; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent migration run %d failed: %v", i, err)
		}
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("reapply migrations: %v", err)
	}

	for _, table := range []string{
		"users", "worlds", "world_memberships", "authorization_grants", "schema_migrations",
	} {
		var exists bool
		err := db.QueryRowContext(ctx,
			"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1)",
			table,
		).Scan(&exists)
		if err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if !exists {
			t.Errorf("expected table %q to exist after migration", table)
		}
	}
}
