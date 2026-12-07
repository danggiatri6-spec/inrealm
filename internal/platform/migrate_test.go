package platform

import (
	"strings"
	"testing"
)

func TestEmbeddedMigrationsArePresentAndOrdered(t *testing.T) {
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("expected at least one embedded migration")
	}
	last := ""
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		if last != "" && entry.Name() < last {
			t.Fatalf("migrations are not ordered: %q before %q", entry.Name(), last)
		}
		last = entry.Name()
		content, err := migrationFiles.ReadFile("migrations/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if len(content) == 0 {
			t.Fatalf("migration %s is empty", entry.Name())
		}
	}
	if last == "" {
		t.Fatal("no SQL migrations found")
	}
}
