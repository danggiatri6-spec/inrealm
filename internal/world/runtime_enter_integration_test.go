package world

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLStoreTwoUsersEnterSameWorldInstance(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	createUser := func(label string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, "INSERT INTO users(email, display_name) VALUES($1,$2) RETURNING id::text",
			fmt.Sprintf("%s-%s@example.test", label, suffix), label).Scan(&id); err != nil { t.Fatalf("create user: %v", err) }
		return id
	}
	ownerID, visitorID := createUser("runtime-owner"), createUser("runtime-visitor")
	store := SQLStore{DB:db}
	w, err := store.Create(ctx, ownerID, CreateInput{
		Slug:"runtime-"+time.Now().UTC().Format("20060102150405"),
		Name:"Runtime Verification", Type:TypeResident, Visibility:VisibilityPublic,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, ownerID, w.ID, UpdateInput{State:&active}); err != nil { t.Fatalf("activate world: %v", err) }
	pkg, err := store.PublishScenePackage(ctx, ownerID, w.ID, PublishScenePackageInput{
		SceneID:"presence-test", Version:"1", Name:"Presence Test",
		ManifestURL:"https://assets.example.test/presence/manifest.json",
		ManifestSHA256:"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	if err != nil { t.Fatalf("publish scene package: %v", err) }

	input := EnterWorldInput{ScenePackageID:pkg.ID, RoomKey:"main", ClientBuild:"integration-test", ProtocolVersion:runtimeProtocolVersion}
	first, err := store.EnterWorld(ctx, ownerID, w.ID, input)
	if err != nil { t.Fatalf("owner enter: %v", err) }
	second, err := store.EnterWorld(ctx, visitorID, w.ID, input)
	if err != nil { t.Fatalf("visitor enter: %v", err) }
	if first.WorldInstanceID != second.WorldInstanceID { t.Fatalf("users resolved to different instances: %s != %s", first.WorldInstanceID, second.WorldInstanceID) }
	if first.SessionID == second.SessionID { t.Fatal("different users received the same session id") }

	one, err := store.ConsumeWorldSessionTicket(ctx, first.WSTicket)
	if err != nil { t.Fatalf("consume first websocket ticket: %v", err) }
	two, err := store.ConsumeWorldSessionTicket(ctx, second.WSTicket)
	if err != nil { t.Fatalf("consume second websocket ticket: %v", err) }
	if one.WorldInstanceID != two.WorldInstanceID || one.UserID != ownerID || two.UserID != visitorID {
		t.Fatalf("ticket identities do not match shared instance: first=%+v second=%+v", one, two)
	}
	if _, err := store.ConsumeWorldSessionTicket(ctx, first.WSTicket); err == nil {
		t.Fatal("websocket ticket must be single-use")
	}
}
