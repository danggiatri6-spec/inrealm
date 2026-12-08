package world

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/landimpact"
)

func TestSQLLandStoreRezEnforcesParcelOwnerAndRegionBudgets(t *testing.T) {
	dsn:=os.Getenv("DATABASE_URL")
	if dsn=="" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx,cancel:=context.WithTimeout(context.Background(),45*time.Second)
	defer cancel()
	db,err:=platform.OpenDatabase(ctx,dsn)
	if err!=nil { t.Fatalf("open database: %v",err) }
	defer db.Close()
	if err:=platform.Migrate(ctx,db);err!=nil { t.Fatalf("migrate: %v",err) }

	suffix:=time.Now().UTC().Format("20060102150405.000000000")
	var ownerID string
	if err:=db.QueryRowContext(ctx,"INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("land-rez-%s@example.test",suffix),"Land Rez Owner").Scan(&ownerID);err!=nil { t.Fatalf("create owner: %v",err) }
	worldStore:=SQLStore{DB:db}
	w,err:=worldStore.Create(ctx,ownerID,CreateInput{Slug:"land-rez-"+suffix,Name:"Land Rez",Type:TypeResident,Visibility:VisibilityPrivate})
	if err!=nil { t.Fatalf("create world: %v",err) }
	active:=StateActive
	if _,err:=worldStore.Update(ctx,ownerID,w.ID,UpdateInput{State:&active});err!=nil { t.Fatalf("activate world: %v",err) }
	pkg,err:=worldStore.PublishScenePackage(ctx,ownerID,w.ID,PublishScenePackageInput{
		SceneID:"land-rez",Version:"1",Name:"Land Rez",
		ManifestURL:"https://assets.example.test/land-rez/manifest.json",
		ManifestSHA256:"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
	})
	if err!=nil { t.Fatalf("publish scene package: %v",err) }
	entry,err:=worldStore.EnterWorld(ctx,ownerID,w.ID,EnterWorldInput{
		ScenePackageID:pkg.ID,RoomKey:"land-rez",ProtocolVersion:runtimeProtocolVersion,
	})
	if err!=nil { t.Fatalf("enter world: %v",err) }

	landStore:=SQLLandStore{DB:db,Hub:NewPresenceHub()}
	region,err:=landStore.GetLandRegion(ctx,ownerID,w.ID,0,0)
	if err!=nil { t.Fatalf("initialize land region: %v",err) }
	if _,err:=db.ExecContext(ctx,"UPDATE world_land_regions SET land_impact_capacity=2 WHERE world_id=$1 AND region_x=0 AND region_y=0",w.ID);err!=nil {
		t.Fatalf("set test region capacity: %v",err)
	}

	input:=RezLandLinksetInput{RegionX:0,RegionY:0,CellX:1,CellY:1,PrimCount:2}
	result,err:=landStore.RezLandLinkset(ctx,ownerID,entry.WorldInstanceID,input)
	if err!=nil { t.Fatalf("rez within capacity: %v",err) }
	if result.LandImpact!=2 || result.ParcelUsedLandImpact!=2 || result.RegionUsedLandImpact!=2 || result.ParcelCapacity!=2 {
		t.Fatalf("unexpected quota result: %+v",result)
	}
	if _,err:=landStore.RezLandLinkset(ctx,ownerID,entry.WorldInstanceID,RezLandLinksetInput{
		RegionX:0,RegionY:0,CellX:2,CellY:1,PrimCount:1,
	});!errors.Is(err,ErrLandQuotaExceeded) {
		t.Fatalf("rez beyond region capacity must fail, got %v",err)
	}
	if _,err:=landStore.RezLandLinkset(ctx,ownerID,entry.WorldInstanceID,RezLandLinksetInput{
		RegionX:0,RegionY:0,CellX:3,CellY:1,PrimCount:1,IsMesh:true,
	});!errors.Is(err,landimpact.ErrUnknownWeights) {
		t.Fatalf("modern path without trusted weights must fail closed, got %v",err)
	}
	var activeCount,used int64
	if err:=db.QueryRowContext(ctx,`SELECT count(*),COALESCE(sum(land_impact),0) FROM world_land_linksets
		WHERE world_id=$1 AND state='active' AND deleted_at IS NULL AND land_impact_known=TRUE`,w.ID).Scan(&activeCount,&used);err!=nil {
		t.Fatalf("query linkset ledger: %v",err)
	}
	if activeCount!=1 || used!=2 { t.Fatalf("failed rez changed ledger: count=%d used=%d",activeCount,used) }
	var cached int64
	if err:=db.QueryRowContext(ctx,"SELECT used_land_impact FROM world_land_parcels WHERE id=$1",region.Parcels[0].ID).Scan(&cached);err!=nil {
		t.Fatalf("read parcel cache: %v",err)
	}
	if cached!=2 { t.Fatalf("parcel LI cache=%d, want 2",cached) }
	var eventCount int
	if err:=db.QueryRowContext(ctx,"SELECT count(*) FROM world_instance_events WHERE instance_id=$1 AND event_type='land.linkset.rezzed'",entry.WorldInstanceID).Scan(&eventCount);err!=nil {
		t.Fatalf("count rez events: %v",err)
	}
	if eventCount!=1 { t.Fatalf("rez event count=%d, want 1",eventCount) }
}

func TestRezLandLinksetRejectsModernPathWithoutTrustedWeights(t *testing.T) {
	store:=SQLLandStore{}
	_,err:=store.RezLandLinkset(context.Background(),"123e4567-e89b-42d3-a456-426614174000","223e4567-e89b-42d3-a456-426614174000",RezLandLinksetInput{
		PrimCount:1,IsMesh:true,
	})
	if !errors.Is(err,landimpact.ErrUnknownWeights) { t.Fatalf("expected unknown weights, got %v",err) }
}
