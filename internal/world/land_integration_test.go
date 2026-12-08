package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLLandStoreInitializesCompleteDefaultRegionOnce(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	var ownerID string
	if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("land-region-%s@example.test", suffix), "Land Region Owner").Scan(&ownerID); err != nil {
		t.Fatalf("create owner: %v", err)
	}
	worldStore := SQLStore{DB: db}
	w, err := worldStore.Create(ctx, ownerID, CreateInput{
		Slug: "land-region-" + suffix, Name: "Land Region", Type: TypeResident, Visibility: VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create world: %v", err) }

	landStore := SQLLandStore{DB: db}
	first, err := landStore.GetLandRegion(ctx, ownerID, w.ID, -3, 8)
	if err != nil { t.Fatalf("initialize land region: %v", err) }
	if first.Revision != 1 || first.LandImpactCapacity != 22500 || first.ObjectBonus != 1 {
		t.Fatalf("unexpected region defaults: %+v", first)
	}
	if len(first.Parcels) != 1 || len(first.Cells) != 4096 {
		t.Fatalf("expected one default parcel and 4096 cells, got %d parcels and %d cells", len(first.Parcels), len(first.Cells))
	}
	if first.Parcels[0].OwnerUserID == nil || *first.Parcels[0].OwnerUserID != ownerID {
		t.Fatalf("default parcel must be owned by world owner: %+v", first.Parcels[0])
	}
	seen := make(map[[2]int16]struct{}, 4096)
	for _, cell := range first.Cells {
		key := [2]int16{cell.CellX, cell.CellY}
		if _, exists := seen[key]; exists { t.Fatalf("duplicate land cell: %+v", cell) }
		seen[key] = struct{}{}
		if cell.ParcelID != first.Parcels[0].ID { t.Fatalf("default cell assigned to unexpected parcel: %+v", cell) }
	}
	second, err := landStore.GetLandRegion(ctx, ownerID, w.ID, -3, 8)
	if err != nil { t.Fatalf("read initialized land region: %v", err) }
	if second.Parcels[0].ID != first.Parcels[0].ID || second.Revision != first.Revision {
		t.Fatalf("repeated read must not reinitialize or revise region: first=%+v second=%+v", first, second)
	}
	var cellCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM world_land_cells WHERE world_id=$1 AND region_x=-3 AND region_y=8", w.ID).Scan(&cellCount); err != nil {
		t.Fatalf("count persisted land cells: %v", err)
	}
	if cellCount != 4096 { t.Fatalf("persisted cell count = %d, want 4096", cellCount) }

	visitorID := createLandTestUser(t, db, suffix)
	if _, err := landStore.GetLandRegion(ctx, visitorID, w.ID, -3, 8); !errors.Is(err, ErrNotFound) {
		t.Fatalf("private world must remain hidden from non-members, got %v", err)
	}
}

func createLandTestUser(t *testing.T, db *sql.DB, suffix string) string {
	t.Helper()
	var id string
	if err := db.QueryRow("INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("land-region-visitor-%s@example.test", suffix), "Land Region Visitor").Scan(&id); err != nil {
		t.Fatalf("create visitor: %v", err)
	}
	return id
}
