package scenedelivery

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/world"
)

func TestSQLUploadSessionsAreOwnerScopedAndCappedPerWorld(t *testing.T) {
	dsn:=os.Getenv("DATABASE_URL")
	if dsn=="" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second)
	defer cancel()
	db,err:=platform.OpenDatabase(ctx,dsn)
	if err!=nil { t.Fatalf("open test database: %v",err) }
	defer db.Close()
	if err:=platform.Migrate(ctx,db); err!=nil { t.Fatalf("apply migrations: %v",err) }

	suffix:=time.Now().UTC().Format("20060102150405.000000000")
	createUser:=func(label string) string {
		t.Helper()
		var id string
		err:=db.QueryRowContext(ctx,"INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
			fmt.Sprintf("scene-upload-%s-%s@example.test",label,suffix),label).Scan(&id)
		if err!=nil { t.Fatalf("create user: %v",err) }
		return id
	}
	ownerID:=createUser("owner")
	otherID:=createUser("other")
	worldStore:=world.SQLStore{DB:db}
	w,err:=worldStore.Create(ctx,ownerID,world.CreateInput{
		Slug:"scene-upload-"+suffix,Name:"Upload Test World",Type:world.TypeResident,Visibility:world.VisibilityPrivate,
	})
	if err!=nil { t.Fatalf("create world: %v",err) }
	store:=SQLUploadStore{DB:db}
	if _,err:=store.CreateUploadSession(ctx,otherID,w.ID); err!=ErrUploadForbidden {
		t.Fatalf("non-owner upload session error=%v, want forbidden",err)
	}
	sessions:=make([]UploadSession,0,MaxActiveUploads)
	for i:=0;i<MaxActiveUploads;i++ {
		session,err:=store.CreateUploadSession(ctx,ownerID,w.ID)
		if err!=nil { t.Fatalf("create upload session %d: %v",i,err) }
		sessions=append(sessions,session)
	}
	if _,err:=store.CreateUploadSession(ctx,ownerID,w.ID); err!=ErrUploadLimit {
		t.Fatalf("fourth active upload error=%v, want limit",err)
	}
	max,err:=store.ClaimUpload(ctx,ownerID,sessions[0].ID)
	if err!=nil || max!=MaxUploadBytes { t.Fatalf("claim upload max=%d err=%v",max,err) }
	if _,err:=store.ClaimUpload(ctx,ownerID,sessions[0].ID); err!=ErrUploadUnavailable {
		t.Fatalf("second claim error=%v, want unavailable",err)
	}
	if err:=store.FinishUpload(ctx,ownerID,sessions[0].ID,17,"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); err!=nil {
		t.Fatalf("finish upload: %v",err)
	}
	var status string
	if err:=db.QueryRowContext(ctx,"SELECT status FROM world_scene_upload_sessions WHERE id=$1",sessions[0].ID).Scan(&status); err!=nil {
		t.Fatalf("read upload status: %v",err)
	}
	if status!="uploaded" { t.Fatalf("status=%q, want uploaded",status) }
}
