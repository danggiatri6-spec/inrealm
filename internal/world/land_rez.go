package world

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/landimpact"
)

type RezLandLinksetInput struct {
	RegionX int32 `json:"region_x"`
	RegionY int32 `json:"region_y"`
	CellX int16 `json:"cell_x"`
	CellY int16 `json:"cell_y"`
	PrimCount uint32 `json:"prim_count"`
	IsMesh bool `json:"is_mesh"`
	PhysicsShape landimpact.PhysicsShape `json:"physics_shape"`
	RootPhysicsShape landimpact.PhysicsShape `json:"root_physics_shape"`
	UsesNormalOrSpecularMap bool `json:"uses_normal_or_specular_map"`
	ObjectPayload json.RawMessage `json:"object_payload,omitempty"`
	Transform json.RawMessage `json:"transform,omitempty"`
}

type RezLandLinksetResult struct {
	ID string `json:"id"`
	EntityID string `json:"entity_id"`
	WorldID string `json:"world_id"`
	RegionX int32 `json:"region_x"`
	RegionY int32 `json:"region_y"`
	ParcelID string `json:"parcel_id"`
	PrimCount uint32 `json:"prim_count"`
	LandImpact uint64 `json:"land_impact"`
	ParcelUsedLandImpact int64 `json:"parcel_used_land_impact"`
	ParcelCapacity int64 `json:"parcel_capacity"`
	OwnerPoolUsedLandImpact int64 `json:"owner_pool_used_land_impact"`
	OwnerPoolCapacity int64 `json:"owner_pool_capacity"`
	RegionUsedLandImpact int64 `json:"region_used_land_impact"`
	RegionCapacity int64 `json:"region_capacity"`
}

var (
	ErrLandBuildForbidden = errors.New("parcel build permission denied")
	ErrLandQuotaExceeded = errors.New("land impact quota exceeded")
	ErrLandAccountingUnknown = errors.New("existing land impact accounting is unknown")
)

func normalizeLandJSON(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 { return []byte("{}"), nil }
	if len(raw) > 64*1024 { return nil, fmt.Errorf("%w: JSON metadata exceeds 64 KiB", ErrInvalidLandMutation) }
	var value map[string]json.RawMessage
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return nil, fmt.Errorf("%w: metadata must be a JSON object", ErrInvalidLandMutation)
	}
	return json.Marshal(value)
}

// RezLandLinkset performs the first authoritative, quota-consuming rez path.
// This initial profile intentionally accepts only legacy prim-only linksets;
// modern mesh/physics/material weights require a trusted import pipeline and
// cannot be supplied as creator-controlled numbers.
func (s SQLLandStore) RezLandLinkset(ctx context.Context, userID, instanceID string, in RezLandLinksetInput) (RezLandLinksetResult, error) {
	if s.DB == nil { return RezLandLinksetResult{}, errors.New("land database is not configured") }
	if !uuidPattern.MatchString(userID) || !uuidPattern.MatchString(instanceID) {
		return RezLandLinksetResult{}, fmt.Errorf("%w: invalid identity", ErrInvalidLandMutation)
	}
	if in.CellX < 0 || in.CellX > 63 || in.CellY < 0 || in.CellY > 63 || in.PrimCount == 0 || in.PrimCount > 100000 {
		return RezLandLinksetResult{}, fmt.Errorf("%w: invalid cell or prim count", ErrInvalidLandMutation)
	}
	if in.IsMesh || in.PhysicsShape != "" && in.PhysicsShape != landimpact.PhysicsShapePrim ||
		in.RootPhysicsShape != "" && in.RootPhysicsShape != landimpact.PhysicsShapePrim ||
		in.UsesNormalOrSpecularMap {
		return RezLandLinksetResult{}, landimpact.ErrUnknownWeights
	}
	components, err := normalizeComponents(in.ObjectPayload)
	if err != nil { return RezLandLinksetResult{}, fmt.Errorf("%w: %v",ErrInvalidLandMutation,err) }
	var componentMap map[string]json.RawMessage
	if err:=json.Unmarshal(components,&componentMap);err!=nil{return RezLandLinksetResult{},fmt.Errorf("%w: invalid object payload",ErrInvalidLandMutation)}
	if _,hasShape:=componentMap["primitive_shape"];!hasShape {
		if _,hasLegacyShape:=componentMap["shape"];!hasLegacyShape {
			componentMap["primitive_shape"]=json.RawMessage(`"box"`)
			components,err=json.Marshal(componentMap)
			if err!=nil{return RezLandLinksetResult{},err}
		}
	}
	entityTransform:=EntityTransform{Position:[3]float64{0,0,0},Rotation:[4]float64{0,0,0,1},Scale:[3]float64{1,1,1}}
	if len(in.Transform)>0 {
		if err:=json.Unmarshal(in.Transform,&entityTransform);err!=nil{return RezLandLinksetResult{},fmt.Errorf("%w: invalid transform",ErrInvalidLandMutation)}
	}
	if err:=validateTransform(entityTransform);err!=nil{return RezLandLinksetResult{},fmt.Errorf("%w: %v",ErrInvalidLandMutation,err)}
	transform,err:=json.Marshal(entityTransform)
	if err!=nil{return RezLandLinksetResult{},err}
	li, err := landimpact.Calculate(landimpact.Input{
		Profile: landimpact.Profile{ID:landimpact.ProfileSL,Version:landimpact.ProfileVersion2024},
		PrimCount:in.PrimCount, PhysicsShape:landimpact.PhysicsShapePrim,
		RootPhysicsShape:landimpact.PhysicsShapePrim,
	})
	if err != nil { return RezLandLinksetResult{}, err }

	// Initialize a missing region through the same transactional bootstrap path
	// used by the region snapshot API, then re-authorize against the live session
	// inside the mutation transaction below.
	var preflightWorldID string
	if err := s.DB.QueryRowContext(ctx, "SELECT world_id::text FROM world_instances WHERE id=$1", instanceID).Scan(&preflightWorldID); err != nil {
		if errors.Is(err, sql.ErrNoRows) { return RezLandLinksetResult{}, ErrNotFound }
		return RezLandLinksetResult{}, fmt.Errorf("resolve rez world: %w", err)
	}
	if _, err := s.GetLandRegion(ctx,userID,preflightWorldID,in.RegionX,in.RegionY); err != nil {
		return RezLandLinksetResult{}, err
	}
	if err:=validateEntityComponents("primitive",preflightWorldID,components);err!=nil {
		return RezLandLinksetResult{},fmt.Errorf("%w: %v",ErrInvalidLandMutation,err)
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return RezLandLinksetResult{}, fmt.Errorf("begin linkset rez: %w", err) }
	defer tx.Rollback()

	// Require a current editor session and serialize against instance mutations.
	var worldID string
	err = tx.QueryRowContext(ctx, `
		SELECT i.world_id::text
		FROM world_instances i
		JOIN world_memberships m ON m.world_id=i.world_id AND m.user_id=$2
		JOIN world_sessions ws ON ws.instance_id=i.id AND ws.user_id=$2
		WHERE i.id=$1 AND i.status='running'
		  AND m.membership_role IN ('owner','admin','editor')
		  AND ws.status='active' AND ws.lease_expires_at>now()
		FOR UPDATE OF i
	`, instanceID, userID).Scan(&worldID)
	if errors.Is(err, sql.ErrNoRows) { return RezLandLinksetResult{}, ErrEntityForbidden }
	if err != nil { return RezLandLinksetResult{}, fmt.Errorf("authorize linkset rez: %w", err) }

	var regionCapacity int64
	var objectBonus float64
	err = tx.QueryRowContext(ctx, `
		SELECT land_impact_capacity, object_bonus::float8
		FROM world_land_regions WHERE world_id=$1 AND region_x=$2 AND region_y=$3
		FOR UPDATE
	`, worldID, in.RegionX, in.RegionY).Scan(&regionCapacity, &objectBonus)
	if errors.Is(err, sql.ErrNoRows) { return RezLandLinksetResult{}, ErrNotFound }
	if err != nil { return RezLandLinksetResult{}, fmt.Errorf("lock land region for rez: %w", err) }

	var parcelID string
	var allowBuild bool
	var parcelOwner sql.NullString
	var parcelGroup sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT p.id::text, p.allow_build, p.owner_user_id::text, p.owner_group_id::text
		FROM world_land_cells c
		JOIN world_land_parcels p ON p.id=c.parcel_id
		WHERE c.world_id=$1 AND c.region_x=$2 AND c.region_y=$3
		  AND c.cell_x=$4 AND c.cell_y=$5 AND p.archived_at IS NULL
		FOR UPDATE OF p
	`, worldID, in.RegionX, in.RegionY, in.CellX, in.CellY).Scan(&parcelID,&allowBuild,&parcelOwner,&parcelGroup)
	if errors.Is(err, sql.ErrNoRows) { return RezLandLinksetResult{}, ErrLandRegionIntegrity }
	if err != nil { return RezLandLinksetResult{}, fmt.Errorf("resolve rez parcel: %w", err) }
	if !allowBuild { return RezLandLinksetResult{}, ErrLandBuildForbidden }
	if parcelGroup.Valid {
		return RezLandLinksetResult{}, fmt.Errorf("%w: group-deeded parcel rez is not enabled until group authorization is implemented", ErrLandBuildForbidden)
	}
	_ = parcelOwner // allow_build is the current parcel policy gate; ownership does not bypass it.

	var parcelArea int64
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM world_land_cells WHERE parcel_id=$1
	`, parcelID).Scan(&parcelArea); err != nil { return RezLandLinksetResult{}, fmt.Errorf("count parcel area: %w", err) }
	parcelCapacity, err := landimpact.CalculateParcelCapacity(landimpact.CapacityInput{
		RegionCapacity:uint64(regionCapacity), AreaSquareMeters:uint64(parcelArea*16), ObjectBonus:objectBonus,
	})
	if err != nil { return RezLandLinksetResult{}, err }

	var ownerArea int64
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*)
		FROM world_land_cells c JOIN world_land_parcels p ON p.id=c.parcel_id
		WHERE c.world_id=$1 AND c.region_x=$2 AND c.region_y=$3
		  AND p.owner_user_id=$4 AND p.archived_at IS NULL
	`, worldID, in.RegionX, in.RegionY, userID).Scan(&ownerArea); err != nil {
		return RezLandLinksetResult{}, fmt.Errorf("count owner land pool: %w", err)
	}
	if ownerArea == 0 { return RezLandLinksetResult{}, ErrLandBuildForbidden }
	ownerCapacity, err := landimpact.CalculateOwnerPoolCapacity(landimpact.CapacityInput{
		RegionCapacity:uint64(regionCapacity), AreaSquareMeters:uint64(ownerArea*16), ObjectBonus:objectBonus,
	})
	if err != nil { return RezLandLinksetResult{}, err }

	var parcelUsed, ownerUsed, regionUsed int64
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM world_land_linksets
		WHERE world_id=$1 AND region_x=$2 AND region_y=$3
		  AND state='active' AND deleted_at IS NULL AND land_impact_known=FALSE
	`, worldID,in.RegionX,in.RegionY).Scan(&parcelUsed); err != nil { return RezLandLinksetResult{}, err }
	if parcelUsed > 0 { return RezLandLinksetResult{}, ErrLandAccountingUnknown }
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(sum(land_impact),0) FROM world_land_linksets
		WHERE parcel_id=$1 AND state='active' AND deleted_at IS NULL AND land_impact_known=TRUE
	`, parcelID).Scan(&parcelUsed); err != nil { return RezLandLinksetResult{}, err }
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(sum(l.land_impact),0)
		FROM world_land_linksets l
		JOIN world_land_parcels p ON p.id=l.parcel_id
		WHERE l.world_id=$1 AND l.region_x=$2 AND l.region_y=$3
		  AND l.owner_user_id=$4 AND l.state='active' AND l.deleted_at IS NULL
		  AND l.land_impact_known=TRUE AND p.archived_at IS NULL
	`, worldID,in.RegionX,in.RegionY,userID).Scan(&ownerUsed); err != nil { return RezLandLinksetResult{}, err }
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(sum(land_impact),0) FROM world_land_linksets
		WHERE world_id=$1 AND region_x=$2 AND region_y=$3
		  AND state='active' AND deleted_at IS NULL AND land_impact_known=TRUE
	`, worldID,in.RegionX,in.RegionY).Scan(&regionUsed); err != nil { return RezLandLinksetResult{}, err }

	add := int64(li.LandImpact)
	if parcelUsed+add > int64(parcelCapacity) || ownerUsed+add > int64(ownerCapacity) || regionUsed+add > regionCapacity {
		return RezLandLinksetResult{}, ErrLandQuotaExceeded
	}
	entity,err:=scanEntity(tx.QueryRowContext(ctx,`
		INSERT INTO world_entities(world_id,instance_id,owner_user_id,entity_type,transform,components)
		VALUES($1,$2,$3,'primitive',$4::jsonb,$5::jsonb) RETURNING `+entityReturning,
		worldID,instanceID,userID,string(transform),string(components)))
	if err!=nil{return RezLandLinksetResult{},fmt.Errorf("create runtime entity for linkset: %w",err)}
	var linksetID string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_land_linksets(
			world_id,region_x,region_y,parcel_id,owner_user_id,entity_id,prim_count,
			is_mesh,physics_shape,root_physics_shape,uses_normal_or_specular_map,
			land_impact_profile,land_impact_profile_version,land_impact_known,land_impact,
			weight_source,object_payload,transform
		) VALUES($1,$2,$3,$4,$5,$6,$7,FALSE,'prim','prim',FALSE,$8,$9,TRUE,$10,'legacy-prim-count',$11::jsonb,$12::jsonb)
		RETURNING id::text
	`,worldID,in.RegionX,in.RegionY,parcelID,userID,entity.ID,in.PrimCount,li.ProfileID,li.ProfileVersion,li.LandImpact,string(components),string(transform)).Scan(&linksetID)
	if err != nil { return RezLandLinksetResult{}, fmt.Errorf("insert authoritative linkset: %w", err) }
	newParcelUsed:=parcelUsed+add
	if _,err:=tx.ExecContext(ctx,`UPDATE world_land_parcels SET used_land_impact=$2,updated_at=now() WHERE id=$1`,parcelID,newParcelUsed);err!=nil {
		return RezLandLinksetResult{},fmt.Errorf("update parcel LI cache: %w",err)
	}
	entitySequence,err:=nextEntitySequence(ctx,tx,instanceID)
	if err!=nil{return RezLandLinksetResult{},err}
	entityEventPayload,_:=json.Marshal(entity)
	if err:=insertEntityEvent(ctx,tx,instanceID,userID,entity.ID,"entity.created",entitySequence,entityEventPayload);err!=nil{return RezLandLinksetResult{},err}
	landSequence,err:=nextEntitySequence(ctx,tx,instanceID)
	if err!=nil{return RezLandLinksetResult{},err}
	landEventPayload,_:=json.Marshal(map[string]any{"id":linksetID,"entity_id":entity.ID,"parcel_id":parcelID,"region_x":in.RegionX,"region_y":in.RegionY,"cell_x":in.CellX,"cell_y":in.CellY,"prim_count":in.PrimCount,"land_impact":li.LandImpact})
	if err:=insertEntityEvent(ctx,tx,instanceID,userID,entity.ID,"land.linkset.rezzed",landSequence,landEventPayload);err!=nil{return RezLandLinksetResult{},err}
	if err:=tx.Commit();err!=nil{return RezLandLinksetResult{},fmt.Errorf("commit linkset rez: %w",err)}
	if s.Hub!=nil {
		s.Hub.publish(PresenceEvent{ProtocolVersion:runtimeProtocolVersion,Type:"entity.created",WorldInstanceID:instanceID,UserID:userID,Sequence:entitySequence,Payload:entityEventPayload,At:time.Now().UTC()})
		s.Hub.publish(PresenceEvent{ProtocolVersion:runtimeProtocolVersion,Type:"land.linkset.rezzed",WorldInstanceID:instanceID,UserID:userID,Sequence:landSequence,Payload:landEventPayload,At:time.Now().UTC()})
	}
	return RezLandLinksetResult{
		ID:linksetID,EntityID:entity.ID,WorldID:worldID,RegionX:in.RegionX,RegionY:in.RegionY,ParcelID:parcelID,
		PrimCount:in.PrimCount,LandImpact:li.LandImpact,ParcelUsedLandImpact:newParcelUsed,
		ParcelCapacity:int64(parcelCapacity),OwnerPoolUsedLandImpact:ownerUsed+add,
		OwnerPoolCapacity:int64(ownerCapacity),RegionUsedLandImpact:regionUsed+add,RegionCapacity:regionCapacity,
	},nil
}



type DeleteLandLinksetInput struct {
	BaseRevision int64 `json:"base_revision"`
}

type DeleteLandLinksetResult struct {
	ID string `json:"id"`
	Revision int64 `json:"revision"`
	ParcelID string `json:"parcel_id"`
	ParcelUsedLandImpact int64 `json:"parcel_used_land_impact"`
	ReleasedLandImpact int64 `json:"released_land_impact"`
}

func (s SQLLandStore) DeleteLandLinkset(ctx context.Context,userID,instanceID,linksetID string,in DeleteLandLinksetInput)(DeleteLandLinksetResult,error){
	if s.DB==nil{return DeleteLandLinksetResult{},errors.New("land database is not configured")}
	if !uuidPattern.MatchString(userID)||!uuidPattern.MatchString(instanceID)||!uuidPattern.MatchString(linksetID)||in.BaseRevision<1{
		return DeleteLandLinksetResult{},fmt.Errorf("%w: invalid linkset ID or base_revision",ErrInvalidLandMutation)
	}
	tx,err:=s.DB.BeginTx(ctx,nil)
	if err!=nil{return DeleteLandLinksetResult{},fmt.Errorf("begin linkset delete: %w",err)}
	defer tx.Rollback()

	var worldID string
	err=tx.QueryRowContext(ctx,`
		SELECT i.world_id::text FROM world_instances i
		JOIN world_memberships m ON m.world_id=i.world_id AND m.user_id=$2
		JOIN world_sessions ws ON ws.instance_id=i.id AND ws.user_id=$2
		WHERE i.id=$1 AND i.status='running'
		  AND m.membership_role IN ('owner','admin','editor')
		  AND ws.status='active' AND ws.lease_expires_at>now()
		FOR UPDATE OF i
	`,instanceID,userID).Scan(&worldID)
	if errors.Is(err,sql.ErrNoRows){return DeleteLandLinksetResult{},ErrEntityForbidden}
	if err!=nil{return DeleteLandLinksetResult{},fmt.Errorf("authorize linkset delete: %w",err)}

	var regionX,regionY int32
	var parcelID string
	var entityID sql.NullString
	err=tx.QueryRowContext(ctx,`
		SELECT region_x,region_y,parcel_id::text,entity_id::text FROM world_land_linksets
		WHERE id=$1 AND world_id=$2 AND state='active' AND deleted_at IS NULL
	`,linksetID,worldID).Scan(&regionX,&regionY,&parcelID,&entityID)
	if errors.Is(err,sql.ErrNoRows){return DeleteLandLinksetResult{},ErrNotFound}
	if err!=nil{return DeleteLandLinksetResult{},fmt.Errorf("resolve linkset region and parcel: %w",err)}

	var lockedRegion string
	err=tx.QueryRowContext(ctx,`
		SELECT world_id::text FROM world_land_regions
		WHERE world_id=$1 AND region_x=$2 AND region_y=$3 FOR UPDATE
	`,worldID,regionX,regionY).Scan(&lockedRegion)
	if errors.Is(err,sql.ErrNoRows){return DeleteLandLinksetResult{},ErrNotFound}
	if err!=nil{return DeleteLandLinksetResult{},fmt.Errorf("lock linkset region: %w",err)}
	var lockedParcel string
	err=tx.QueryRowContext(ctx,`
		SELECT id::text FROM world_land_parcels
		WHERE id=$1 AND world_id=$2 AND region_x=$3 AND region_y=$4
		FOR UPDATE
	`,parcelID,worldID,regionX,regionY).Scan(&lockedParcel)
	if errors.Is(err,sql.ErrNoRows){return DeleteLandLinksetResult{},ErrNotFound}
	if err!=nil{return DeleteLandLinksetResult{},fmt.Errorf("lock linkset parcel: %w",err)}

	var currentRevision int64
	var currentLI sql.NullInt64
	err=tx.QueryRowContext(ctx,`
		SELECT revision,land_impact FROM world_land_linksets
		WHERE id=$1 AND world_id=$2 AND parcel_id=$3 AND state='active' AND deleted_at IS NULL
		FOR UPDATE
	`,linksetID,worldID,parcelID).Scan(&currentRevision,&currentLI)
	if errors.Is(err,sql.ErrNoRows){return DeleteLandLinksetResult{},ErrNotFound}
	if err!=nil{return DeleteLandLinksetResult{},fmt.Errorf("lock linkset: %w",err)}
	if currentRevision!=in.BaseRevision{return DeleteLandLinksetResult{},ErrEntityRevision}
	var unknownCount int
	if err:=tx.QueryRowContext(ctx,`
		SELECT count(*) FROM world_land_linksets
		WHERE parcel_id=$1 AND state='active' AND deleted_at IS NULL
		  AND land_impact_known=FALSE AND id<>$2
	`,parcelID,linksetID).Scan(&unknownCount);err!=nil{return DeleteLandLinksetResult{},err}
	if unknownCount>0{return DeleteLandLinksetResult{},ErrLandAccountingUnknown}

	var released int64
	if currentLI.Valid{released=currentLI.Int64}
	var revision int64
	err=tx.QueryRowContext(ctx,`
		UPDATE world_land_linksets SET state='deleted',deleted_at=now(),
			revision=revision+1,updated_at=now()
		WHERE id=$1 AND revision=$2 RETURNING revision
	`,linksetID,in.BaseRevision).Scan(&revision)
	if errors.Is(err,sql.ErrNoRows){return DeleteLandLinksetResult{},ErrEntityRevision}
	if err!=nil{return DeleteLandLinksetResult{},fmt.Errorf("mark linkset deleted: %w",err)}

	var parcelUsed int64
	if err:=tx.QueryRowContext(ctx,`
		SELECT COALESCE(sum(land_impact),0) FROM world_land_linksets
		WHERE parcel_id=$1 AND state='active' AND deleted_at IS NULL AND land_impact_known=TRUE
	`,parcelID).Scan(&parcelUsed);err!=nil{return DeleteLandLinksetResult{},err}
	if _,err:=tx.ExecContext(ctx,`
		UPDATE world_land_parcels SET used_land_impact=$2,updated_at=now() WHERE id=$1
	`,parcelID,parcelUsed);err!=nil{return DeleteLandLinksetResult{},fmt.Errorf("reconcile parcel LI cache: %w",err)}

	var entitySequence int64
	var entityPayload []byte
	if entityID.Valid {
		var entity Entity
		entity,err=scanEntity(tx.QueryRowContext(ctx,`
			UPDATE world_entities SET deleted_at=now(),revision=revision+1,updated_at=now()
			WHERE id=$1 AND instance_id=$2 AND deleted_at IS NULL
			RETURNING `+entityReturning,entityID.String,instanceID))
		if err!=nil{return DeleteLandLinksetResult{},fmt.Errorf("delete linked runtime entity: %w",err)}
		entitySequence,err=nextEntitySequence(ctx,tx,instanceID)
		if err!=nil{return DeleteLandLinksetResult{},err}
		entityPayload,_=json.Marshal(map[string]any{"id":entity.ID,"revision":entity.Revision})
		if err:=insertEntityEvent(ctx,tx,instanceID,userID,entity.ID,"entity.deleted",entitySequence,entityPayload);err!=nil{return DeleteLandLinksetResult{},err}
	}
	sequence,err:=nextEntitySequence(ctx,tx,instanceID)
	if err!=nil{return DeleteLandLinksetResult{},err}
	payload,_:=json.Marshal(map[string]any{"id":linksetID,"entity_id":entityID.String,"parcel_id":parcelID,"revision":revision,"released_land_impact":released})
	var eventEntityID any
	if entityID.Valid { eventEntityID=entityID.String }
	if _,err:=tx.ExecContext(ctx,`
		INSERT INTO world_instance_events(instance_id,sequence,event_type,actor_user_id,entity_id,payload)
		VALUES($1,$2,'land.linkset.deleted',$3,$4,$5::jsonb)
	`,instanceID,sequence,userID,eventEntityID,string(payload));err!=nil{return DeleteLandLinksetResult{},fmt.Errorf("append land linkset delete event: %w",err)}
	if err:=tx.Commit();err!=nil{return DeleteLandLinksetResult{},fmt.Errorf("commit linkset delete: %w",err)}
	if s.Hub!=nil{
		if entityID.Valid{s.Hub.publish(PresenceEvent{ProtocolVersion:runtimeProtocolVersion,Type:"entity.deleted",WorldInstanceID:instanceID,UserID:userID,Sequence:entitySequence,Payload:entityPayload,At:time.Now().UTC()})}
		s.Hub.publish(PresenceEvent{ProtocolVersion:runtimeProtocolVersion,Type:"land.linkset.deleted",WorldInstanceID:instanceID,UserID:userID,Sequence:sequence,Payload:payload,At:time.Now().UTC()})
	}
	return DeleteLandLinksetResult{ID:linksetID,Revision:revision,ParcelID:parcelID,ParcelUsedLandImpact:parcelUsed,ReleasedLandImpact:released},nil
}
