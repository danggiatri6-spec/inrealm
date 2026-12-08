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

func TestSQLSceneClaimKeyIsSingleUseAndCreatesPurchaseEntitlement(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	createUser := func(label string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
			fmt.Sprintf("scene-claim-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}
	ownerID, buyerID, strangerID := createUser("owner"), createUser("buyer"), createUser("stranger")
	worlds := SQLStore{DB: db}
	w, err := worlds.Create(ctx, ownerID, CreateInput{Slug:"claim-"+time.Now().UTC().Format("20060102150405"), Name:"Claim Test", Type:TypeResident, Visibility:VisibilityPrivate})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := worlds.Update(ctx, ownerID, w.ID, UpdateInput{State:&active}); err != nil { t.Fatalf("activate world: %v", err) }
	pkg, err := worlds.PublishScenePackage(ctx, ownerID, w.ID, PublishScenePackageInput{
		SceneID:"claim-test", Version:"1", Name:"Claimable Forest",
		ManifestSHA256:"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		AccessPolicy:"entitlement",
	})
	if err != nil { t.Fatalf("publish package: %v", err) }

	rawKey, _, err := worlds.IssueSceneClaimKey(ctx, ownerID, w.ID, pkg.ID, "verified-order-123", nil)
	if err != nil { t.Fatalf("issue key: %v", err) }
	var storedDigest string
	if err := db.QueryRowContext(ctx, "SELECT key_sha256 FROM scene_claim_keys WHERE source_reference='verified-order-123'").Scan(&storedDigest); err != nil {
		t.Fatalf("read stored digest: %v", err)
	}
	if storedDigest == rawKey { t.Fatal("raw claim key must never be stored") }

	claimed, err := worlds.RedeemSceneClaimKey(ctx, buyerID, rawKey)
	if err != nil { t.Fatalf("redeem key: %v", err) }
	if claimed.ScenePackageID != pkg.ID || claimed.WorldID != w.ID || claimed.Name != "Claimable Forest" {
		t.Fatalf("unexpected claimed scene: %+v", claimed)
	}
	access, err := worlds.GetScenePackageAccess(ctx, buyerID, w.ID, pkg.ID)
	if err != nil || !access.Allowed { t.Fatalf("claimed user must receive package access: access=%+v err=%v", access, err) }
	if _, err := worlds.RedeemSceneClaimKey(ctx, strangerID, rawKey); !errors.Is(err, ErrSceneClaimUnavailable) {
		t.Fatalf("a key must not be claimable twice: %v", err)
	}
	items, err := worlds.ListClaimedScenes(ctx, buyerID)
	if err != nil || len(items) != 1 || items[0].ScenePackageID != pkg.ID {
		t.Fatalf("claimed scene list mismatch: items=%+v err=%v", items, err)
	}
}
