package world

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLStoreWorldOwnershipAndVisibility(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	var ownerID, strangerID string
	if err := db.QueryRowContext(ctx,
		"INSERT INTO users(email, display_name) VALUES ($1, $2) RETURNING id::text",
		fmt.Sprintf("owner-%s@example.test", suffix), "World Owner").Scan(&ownerID); err != nil {
		t.Fatalf("create owner: %v", err)
	}
	if err := db.QueryRowContext(ctx,
		"INSERT INTO users(email, display_name) VALUES ($1, $2) RETURNING id::text",
		fmt.Sprintf("stranger-%s@example.test", suffix), "Visitor").Scan(&strangerID); err != nil {
		t.Fatalf("create visitor: %v", err)
	}

	store := SQLStore{DB: db}
	created, err := store.Create(ctx, ownerID, CreateInput{
		Slug: "integration-" + time.Now().UTC().Format("20060102150405"),
		Name: "Integration Garden", Type: TypeResident, Visibility: VisibilityPublic,
	})
	if err != nil {
		t.Fatalf("create world: %v", err)
	}
	if created.OwnerUserID != ownerID {
		t.Fatalf("owner mismatch: got %s, want %s", created.OwnerUserID, ownerID)
	}

	var role string
	if err := db.QueryRowContext(ctx,
		"SELECT membership_role FROM world_memberships WHERE world_id = $1 AND user_id = $2",
		created.ID, ownerID).Scan(&role); err != nil {
		t.Fatalf("read owner membership: %v", err)
	}
	if role != "owner" {
		t.Fatalf("expected owner membership, got %q", role)
	}

	if _, err := store.Get(ctx, strangerID, created.ID); err != ErrNotFound {
		t.Fatalf("draft public world should not be visible; got %v", err)
	}

	active := StateActive
	updated, err := store.Update(ctx, ownerID, created.ID, UpdateInput{State: &active})
	if err != nil {
		t.Fatalf("activate world: %v", err)
	}
	if updated.State != StateActive {
		t.Fatalf("expected active state, got %q", updated.State)
	}
	if _, err := store.Get(ctx, strangerID, created.ID); err != nil {
		t.Fatalf("active public world should be visible: %v", err)
	}

	newName := "Changed by stranger"
	if _, err := store.Update(ctx, strangerID, created.ID, UpdateInput{Name: &newName}); err != ErrForbidden {
		t.Fatalf("non-owner update should be forbidden; got %v", err)
	}

	items, err := store.List(ctx, strangerID)
	if err != nil {
		t.Fatalf("list public worlds: %v", err)
	}
	found := false
	for _, item := range items {
		if item.ID == created.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("active public world missing from visitor list")
	}
}

func TestSQLStoreLifecycleVisibilityForMembers(t *testing.T){
 dsn:=os.Getenv("DATABASE_URL");if dsn==""{t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 db,err:=platform.OpenDatabase(ctx,dsn);if err!=nil{t.Fatalf("open test database: %v",err)};defer db.Close()
 if err:=platform.Migrate(ctx,db);err!=nil{t.Fatalf("apply migrations: %v",err)}
 suffix:=time.Now().UTC().Format("20060102150405.000000000")
 createUser:=func(label string)string{t.Helper();var id string;if err:=db.QueryRowContext(ctx,"INSERT INTO users(email,display_name) VALUES ($1,$2) RETURNING id::text",fmt.Sprintf("%s-%s@example.test",label,suffix),label).Scan(&id);err!=nil{t.Fatalf("create %s: %v",label,err)};return id}
 ownerID,adminID,residentID:=createUser("lifecycle-owner"),createUser("lifecycle-admin"),createUser("lifecycle-resident")
 store:=SQLStore{DB:db}
 w,err:=store.Create(ctx,ownerID,CreateInput{Slug:"lifecycle-"+time.Now().UTC().Format("20060102150405"),Name:"Lifecycle Test",Type:TypeResident,Visibility:VisibilityPrivate})
 if err!=nil{t.Fatalf("create world: %v",err)}
 if _,err:=store.AddMember(ctx,ownerID,w.ID,adminID,"admin");err!=nil{t.Fatalf("add admin: %v",err)}
 if _,err:=store.AddMember(ctx,ownerID,w.ID,residentID,"resident");err!=nil{t.Fatalf("add resident: %v",err)}
 active:=StateActive;if _,err:=store.Update(ctx,ownerID,w.ID,UpdateInput{State:&active});err!=nil{t.Fatalf("activate world: %v",err)}
 if _,err:=store.Get(ctx,residentID,w.ID);err!=nil{t.Fatalf("active resident should read world: %v",err)}
 suspended:=StateSuspended;if _,err:=store.Update(ctx,ownerID,w.ID,UpdateInput{State:&suspended});err!=nil{t.Fatalf("suspend world: %v",err)}
 if _,err:=store.Get(ctx,residentID,w.ID);err!=ErrNotFound{t.Fatalf("suspended world must be hidden from resident: %v",err)}
 if _,err:=store.Get(ctx,adminID,w.ID);err!=nil{t.Fatalf("admin must retain management visibility: %v",err)}
 if _,err:=store.Get(ctx,ownerID,w.ID);err!=nil{t.Fatalf("owner must retain management visibility: %v",err)}
 residentWorlds,err:=store.List(ctx,residentID);if err!=nil{t.Fatalf("list resident worlds: %v",err)}
 for _,item:=range residentWorlds{if item.ID==w.ID{t.Fatal("suspended world leaked into resident world list")}}
 adminWorlds,err:=store.List(ctx,adminID);if err!=nil{t.Fatalf("list admin worlds: %v",err)}
 found:=false;for _,item:=range adminWorlds{if item.ID==w.ID{found=true;break}}
 if !found{t.Fatal("suspended world must remain visible to admin")}
}
