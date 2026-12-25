package terrain

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/world"
)

// TestSQLStoreCreateLayerEnforcesWorldLimitUnderConcurrency verifies that
// concurrent creators serialize on the World row and cannot exceed 32 layers.
func TestSQLStoreCreateLayerEnforcesWorldLimitUnderConcurrency(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	var ownerID string
	if err := db.QueryRowContext(ctx,
		"INSERT INTO users(email, display_name) VALUES ($1, $2) RETURNING id::text",
		"terrain-layer-race-"+suffix+"@example.test", "Terrain layer race owner").Scan(&ownerID); err != nil {
		t.Fatalf("create owner: %v", err)
	}

	worldStore := world.SQLStore{DB: db}
	created, err := worldStore.Create(ctx, ownerID, world.CreateInput{
		Slug: "terrain-layer-race-" + suffix,
		Name: "Terrain Layer Concurrency World",
		Type: world.TypeResident,
		Visibility: world.VisibilityPrivate,
	})
	if err != nil {
		t.Fatalf("create world: %v", err)
	}

	store := SQLStore{DB: db}
	var currentCount int
	if err := db.QueryRowContext(ctx,
		"SELECT count(*) FROM world_terrain_layers WHERE world_id=$1", created.ID).Scan(&currentCount); err != nil {
		t.Fatalf("count initial layers: %v", err)
	}
	for i := currentCount; i < 31; i++ {
		_, err := store.CreateLayer(ctx, ownerID, created.ID, CreateLayerInput{
			Name: fmt.Sprintf("Pre-limit layer %02d", i+1),
			ReferenceElevationM: float64(i * 10),
			MinHeightOffsetM: -30,
			MaxHeightOffsetM: 80,
		})
		if err != nil {
			t.Fatalf("prepare layer %d of 31: %v", i+1, err)
		}
	}

	const concurrentCreators = 8
	start := make(chan struct{})
	errs := make(chan error, concurrentCreators)
	var wg sync.WaitGroup
	for i := 0; i < concurrentCreators; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			_, createErr := store.CreateLayer(ctx, ownerID, created.ID, CreateLayerInput{
				Name: fmt.Sprintf("Concurrent layer %02d", index+1),
				ReferenceElevationM: float64(1000 + index*100),
				MinHeightOffsetM: -30,
				MaxHeightOffsetM: 80,
			})
			errs <- createErr
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)

	successes := 0
	failures := 0
	for createErr := range errs {
		if createErr == nil {
			successes++
		} else {
			failures++
		}
	}
	if successes != 1 || failures != concurrentCreators-1 {
		t.Fatalf("concurrent creates: successes=%d failures=%d, want 1 success and %d failures",
			successes, failures, concurrentCreators-1)
	}

	if err := db.QueryRowContext(ctx,
		"SELECT count(*) FROM world_terrain_layers WHERE world_id=$1", created.ID).Scan(&currentCount); err != nil {
		t.Fatalf("count layers after concurrent creates: %v", err)
	}
	if currentCount != 32 {
		t.Fatalf("terrain layer count after concurrent creates = %d, want exactly 32", currentCount)
	}
}
