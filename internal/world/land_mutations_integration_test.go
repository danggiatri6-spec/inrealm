package world

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLLandStoreParcelMutationsUseOptimisticRegionRevision(t *testing.T) {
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
		fmt.Sprintf("land-mutation-%s@example.test", suffix), "Land Mutation Owner").Scan(&ownerID); err != nil {
		t.Fatalf("create owner: %v", err)
	}
	worldStore := SQLStore{DB: db}
	w, err := worldStore.Create(ctx, ownerID, CreateInput{
		Slug: "land-mutation-" + suffix, Name: "Land Mutation", Type: TypeResident, Visibility: VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create world: %v", err) }

	landStore := SQLLandStore{DB: db}
	initial, err := landStore.GetLandRegion(ctx, ownerID, w.ID, 4, -2)
	if err != nil { t.Fatalf("initialize region: %v", err) }
	defaultParcelID := initial.Parcels[0].ID

	created, err := landStore.CreateLandParcel(ctx, ownerID, w.ID, 4, -2, CreateLandParcelInput{
		ExpectedRevision: initial.Revision,
		Name: "Garden",
		Description: "Private garden cells",
		Cells: []LandCellCoordinate{{CellX:1,CellY:1},{CellX:2,CellY:1}},
	})
	if err != nil { t.Fatalf("create parcel: %v", err) }
	if created.Revision != initial.Revision+1 || created.ParcelID == defaultParcelID {
		t.Fatalf("unexpected parcel mutation result: %+v", created)
	}

	if _, err := landStore.CreateLandParcel(ctx, ownerID, w.ID, 4, -2, CreateLandParcelInput{
		ExpectedRevision: initial.Revision,
		Name: "Stale",
		Cells: []LandCellCoordinate{{CellX:3,CellY:1}},
	}); !errors.Is(err, ErrLandRevisionConflict) {
		t.Fatalf("stale revision must conflict, got %v", err)
	}
	afterStale, err := landStore.GetLandRegion(ctx, ownerID, w.ID, 4, -2)
	if err != nil { t.Fatalf("read after stale mutation: %v", err) }
	if afterStale.Revision != created.Revision || len(afterStale.Parcels) != 2 {
		t.Fatalf("stale mutation changed persisted land: revision=%d parcels=%d", afterStale.Revision, len(afterStale.Parcels))
	}

	allocated, err := landStore.AllocateLandCells(ctx, ownerID, w.ID, 4, -2, AllocateLandCellsInput{
		ExpectedRevision: created.Revision,
		ParcelID: defaultParcelID,
		Cells: []LandCellCoordinate{{CellX:1,CellY:1},{CellX:2,CellY:1}},
	})
	if err != nil { t.Fatalf("reassign cells to default parcel: %v", err) }
	if allocated.Revision != created.Revision+1 { t.Fatalf("unexpected allocation revision: %+v", allocated) }

	final, err := landStore.GetLandRegion(ctx, ownerID, w.ID, 4, -2)
	if err != nil { t.Fatalf("read final allocation: %v", err) }
	if final.Revision != allocated.Revision || len(final.Parcels) != 1 || final.Parcels[0].ID != defaultParcelID {
		t.Fatalf("empty source parcel should be archived: %+v", final)
	}
	for _, cell := range final.Cells {
		if cell.ParcelID != defaultParcelID { t.Fatalf("cell remained in archived parcel: %+v", cell) }
	}
}
