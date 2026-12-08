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

func TestSQLRuntimeLeaseAcquireRenewTakeoverAndFence(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	var userID string
	if err := db.QueryRowContext(ctx,
		"INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("runtime-lease-%s@example.test", suffix), "Runtime Lease Test").Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	store := SQLStore{DB: db}
	worldRecord, err := store.Create(ctx, userID, CreateInput{
		Slug: "runtime-lease-" + time.Now().UTC().Format("20060102150405"),
		Name: "Runtime Lease Test", Type: TypeResident, Visibility: VisibilityPublic,
	})
	if err != nil {
		t.Fatalf("create world: %v", err)
	}
	active := StateActive
	if _, err := store.Update(ctx, userID, worldRecord.ID, UpdateInput{State: &active}); err != nil {
		t.Fatalf("activate world: %v", err)
	}
	pkg, err := store.PublishScenePackage(ctx, userID, worldRecord.ID, PublishScenePackageInput{
		SceneID: "runtime-lease", Version: "1", Name: "Runtime Lease",
		ManifestURL: "https://assets.example.test/runtime-lease/manifest.json",
		ManifestSHA256: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
	})
	if err != nil {
		t.Fatalf("publish scene package: %v", err)
	}
	entry, err := store.EnterWorld(ctx, userID, worldRecord.ID, EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "main", ProtocolVersion: runtimeProtocolVersion,
	})
	if err != nil {
		t.Fatalf("enter world: %v", err)
	}

	const ttl = 30 * time.Second
	first, err := store.AcquireRuntimeLease(ctx, entry.WorldInstanceID, "runtime-node-a", ttl)
	if err != nil {
		t.Fatalf("first owner acquires lease: %v", err)
	}
	if first.Epoch < 1 || first.OwnerID != "runtime-node-a" {
		t.Fatalf("unexpected initial lease: %+v", first)
	}
	if _, err := store.AcquireRuntimeLease(ctx, entry.WorldInstanceID, "runtime-node-b", ttl); !errors.Is(err, ErrRuntimeLeaseUnavailable) {
		t.Fatalf("second owner must not steal a live lease: %v", err)
	}

	renewed, err := store.RenewRuntimeLease(ctx, first, ttl)
	if err != nil {
		t.Fatalf("owner renews lease: %v", err)
	}
	if renewed.Epoch != first.Epoch || !renewed.ExpiresAt.After(first.ExpiresAt) {
		t.Fatalf("renewal must retain epoch and extend expiry: first=%+v renewed=%+v", first, renewed)
	}

	guardTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin active lease guard transaction: %v", err)
	}
	if err := checkRuntimeLease(ctx, guardTx, renewed); err != nil {
		t.Fatalf("current owner lease guard should pass: %v", err)
	}
	if err := guardTx.Rollback(); err != nil {
		t.Fatalf("rollback active lease guard transaction: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
		UPDATE world_instances SET runtime_lease_expires_at=now()-interval '1 second'
		WHERE id=$1 AND runtime_owner_id=$2 AND runtime_epoch=$3
	`, entry.WorldInstanceID, first.OwnerID, first.Epoch); err != nil {
		t.Fatalf("expire first lease: %v", err)
	}
	second, err := store.AcquireRuntimeLease(ctx, entry.WorldInstanceID, "runtime-node-b", ttl)
	if err != nil {
		t.Fatalf("new owner takes over expired lease: %v", err)
	}
	if second.Epoch != first.Epoch+1 {
		t.Fatalf("takeover must advance fencing epoch: old=%d new=%d", first.Epoch, second.Epoch)
	}
	if _, err := store.RenewRuntimeLease(ctx, first, ttl); !errors.Is(err, ErrRuntimeLeaseLost) {
		t.Fatalf("stale owner must not renew after takeover: %v", err)
	}

	staleTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin stale lease guard transaction: %v", err)
	}
	if err := checkRuntimeLease(ctx, staleTx, first); !errors.Is(err, ErrRuntimeLeaseLost) {
		_ = staleTx.Rollback()
		t.Fatalf("stale owner must be fenced from authoritative writes: %v", err)
	}
	if err := staleTx.Rollback(); err != nil {
		t.Fatalf("rollback stale lease guard transaction: %v", err)
	}
	currentTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin successor lease guard transaction: %v", err)
	}
	if err := checkRuntimeLease(ctx, currentTx, second); err != nil {
		_ = currentTx.Rollback()
		t.Fatalf("successor owner lease guard should pass: %v", err)
	}
	if err := currentTx.Rollback(); err != nil {
		t.Fatalf("rollback successor lease guard transaction: %v", err)
	}
	if err := store.ReleaseRuntimeLease(ctx, first); !errors.Is(err, ErrRuntimeLeaseLost) {
		t.Fatalf("stale owner must not release new owner's lease: %v", err)
	}
	if err := store.ReleaseRuntimeLease(ctx, second); err != nil {
		t.Fatalf("current owner releases lease: %v", err)
	}
	third, err := store.AcquireRuntimeLease(ctx, entry.WorldInstanceID, "runtime-node-c", ttl)
	if err != nil {
		t.Fatalf("third owner acquires released lease: %v", err)
	}
	if third.Epoch != second.Epoch+1 {
		t.Fatalf("release must fence old epoch before next acquisition: second=%d third=%d", second.Epoch, third.Epoch)
	}
}

func TestRuntimeLeaseRequestValidation(t *testing.T) {
	validID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	if err := validateRuntimeLeaseRequest(validID, "node-a", 30*time.Second); err != nil {
		t.Fatalf("valid lease request rejected: %v", err)
	}
	for _, tc := range []struct {
		name, instanceID, ownerID string
		ttl time.Duration
	}{
		{name: "invalid instance", instanceID: "not-a-uuid", ownerID: "node-a", ttl: 30*time.Second},
		{name: "empty owner", instanceID: validID, ownerID: "  ", ttl: 30*time.Second},
		{name: "short ttl", instanceID: validID, ownerID: "node-a", ttl: time.Second},
		{name: "long ttl", instanceID: validID, ownerID: "node-a", ttl: 6*time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateRuntimeLeaseRequest(tc.instanceID, tc.ownerID, tc.ttl); err == nil {
				t.Fatal("invalid lease request was accepted")
			}
		})
	}
}
