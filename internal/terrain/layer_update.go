package terrain

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var ErrLayerRangeConflict = errors.New("terrain layer range conflicts with existing chunks")

type UpdateLayerInput struct {
	ExpectedVersion uint64 `json:"expected_version"`
	Name string `json:"name"`
	ReferenceElevationM float64 `json:"reference_elevation_m"`
	MinHeightOffsetM float64 `json:"min_height_offset_m"`
	MaxHeightOffsetM float64 `json:"max_height_offset_m"`
}

type LayerUpdateStore interface {
	UpdateLayer(ctx context.Context,userID,worldID,layerID string,input UpdateLayerInput)(Layer,error)
}

func(s SQLStore)UpdateLayer(ctx context.Context,userID,worldID,layerID string,input UpdateLayerInput)(Layer,error){
	if input.ExpectedVersion==0||input.ExpectedVersion>uint64(1)<<63-1{return Layer{},errors.New("expected_version must be a positive signed 64-bit integer")}
	if err:=ValidateCreateLayerInput(CreateLayerInput{Name:input.Name,ReferenceElevationM:input.ReferenceElevationM,
		MinHeightOffsetM:input.MinHeightOffsetM,MaxHeightOffsetM:input.MaxHeightOffsetM});err!=nil{return Layer{},err}
	tx,err:=s.DB.BeginTx(ctx,nil);if err!=nil{return Layer{},fmt.Errorf("begin terrain layer update: %w",err)}
	defer tx.Rollback()
	var current Layer
	err=tx.QueryRowContext(ctx,`SELECT l.id::text,l.world_id::text,l.name,l.reference_elevation_m,
		l.min_height_offset_m,l.max_height_offset_m,l.version
		FROM world_terrain_layers l JOIN worlds w ON w.id=l.world_id
		WHERE l.world_id=$1 AND l.id=$2 AND (
			w.owner_user_id=$3 OR EXISTS(SELECT 1 FROM world_memberships m
				WHERE m.world_id=w.id AND m.user_id=$3
				  AND (m.membership_role IN ('owner','admin') OR
				       (w.lifecycle_state='active' AND m.membership_role='editor')))
		)
		FOR UPDATE OF l`,worldID,layerID,userID).Scan(&current.ID,&current.WorldID,&current.Name,
		&current.ReferenceElevationM,&current.MinHeightOffsetM,&current.MaxHeightOffsetM,&current.Version)
	if errors.Is(err,sql.ErrNoRows){
		var exists bool
		if checkErr:=tx.QueryRowContext(ctx,`SELECT EXISTS(SELECT 1 FROM world_terrain_layers WHERE world_id=$1 AND id=$2)`,worldID,layerID).Scan(&exists);checkErr!=nil{return Layer{},checkErr}
		if !exists{return Layer{},ErrNotFound}
		return Layer{},ErrForbidden
	}
	if err!=nil{return Layer{},fmt.Errorf("lock terrain layer for update: %w",err)}
	if current.Version!=input.ExpectedVersion{return Layer{},ErrVersionConflict}
	var outOfRange bool
	if err:=tx.QueryRowContext(ctx,`SELECT EXISTS(
		SELECT 1 FROM world_terrain_layer_chunks c
		CROSS JOIN LATERAL jsonb_array_elements_text(c.height_offsets) AS sample(value)
		WHERE c.world_id=$1 AND c.layer_id=$2
		  AND (sample.value::double precision < $3 OR sample.value::double precision > $4)
	)`,worldID,layerID,input.MinHeightOffsetM,input.MaxHeightOffsetM).Scan(&outOfRange);err!=nil{
		return Layer{},fmt.Errorf("validate existing terrain samples against new layer range: %w",err)
	}
	if outOfRange{return Layer{},ErrLayerRangeConflict}
	var updated Layer
	err=tx.QueryRowContext(ctx,`UPDATE world_terrain_layers SET name=$3,reference_elevation_m=$4,
		min_height_offset_m=$5,max_height_offset_m=$6,version=version+1,updated_at=now()
		WHERE world_id=$1 AND id=$2 AND version=$7
		RETURNING id::text,world_id::text,name,reference_elevation_m,min_height_offset_m,max_height_offset_m,version`,
		worldID,layerID,input.Name,input.ReferenceElevationM,input.MinHeightOffsetM,input.MaxHeightOffsetM,input.ExpectedVersion).
		Scan(&updated.ID,&updated.WorldID,&updated.Name,&updated.ReferenceElevationM,&updated.MinHeightOffsetM,&updated.MaxHeightOffsetM,&updated.Version)
	if err!=nil{return Layer{},fmt.Errorf("update terrain layer: %w",err)}
	var afterCommit func()
	if s.LayerEvents!=nil{afterCommit,err=s.LayerEvents.PersistTerrainLayerMutation(ctx,tx,userID,worldID,layerID,
		"terrain.layer.updated",layerID,updated.Version,0,0);if err!=nil{return Layer{},fmt.Errorf("persist terrain layer update event: %w",err)}}
	if err:=tx.Commit();err!=nil{return Layer{},fmt.Errorf("commit terrain layer update: %w",err)}
	if afterCommit!=nil{afterCommit()}
	return updated,nil
}
