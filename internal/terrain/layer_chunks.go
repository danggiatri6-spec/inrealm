package terrain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

type PutLayerChunkInput struct {
	ExpectedVersion uint64    `json:"expected_version"`
	SamplesPerSide uint32     `json:"samples_per_side"`
	ChunkWorldSize float64    `json:"chunk_world_size"`
	SampleSpacing float64     `json:"sample_spacing"`
	HeightOffsets []float64   `json:"height_offsets"`
}

type LayerChunkStore interface {
	GetLayerChunk(ctx context.Context, userID, worldID, layerID string, chunkX, chunkY int32) (LayerChunk, error)
	PutLayerChunk(ctx context.Context, userID, worldID, layerID string, chunkX, chunkY int32, input PutLayerChunkInput) (LayerChunk, error)
}

func (s SQLStore) getLayerForUser(ctx context.Context, tx *sql.Tx, userID, worldID, layerID string, edit bool) (Layer, error) {
	permission := `(w.owner_user_id=$3 OR
		EXISTS(SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$3
		  AND (m.membership_role IN ('owner','admin') OR
		       (w.lifecycle_state='active' AND m.membership_role='editor'))))`
	if !edit {
		permission = `(w.owner_user_id=$3 OR
		  (w.visibility='public' AND w.lifecycle_state='active') OR
		  EXISTS(SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$3
		    AND (w.lifecycle_state='active' OR m.membership_role IN ('owner','admin'))))`
	}
	query := `SELECT l.id::text,l.world_id::text,l.name,l.reference_elevation_m,
		l.min_height_offset_m,l.max_height_offset_m,l.version
		FROM world_terrain_layers l JOIN worlds w ON w.id=l.world_id
		WHERE l.world_id=$1 AND l.id=$2 AND ` + permission
	if tx != nil { query += " FOR SHARE OF l" }
	var layer Layer
	err := func() error {
		if tx != nil {
			return tx.QueryRowContext(ctx, query, worldID, layerID, userID).Scan(&layer.ID,&layer.WorldID,&layer.Name,&layer.ReferenceElevationM,&layer.MinHeightOffsetM,&layer.MaxHeightOffsetM,&layer.Version)
		}
		return s.DB.QueryRowContext(ctx, query, worldID, layerID, userID).Scan(&layer.ID,&layer.WorldID,&layer.Name,&layer.ReferenceElevationM,&layer.MinHeightOffsetM,&layer.MaxHeightOffsetM,&layer.Version)
	}()
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		var allowed bool
		check := `SELECT EXISTS(SELECT 1 FROM world_terrain_layers WHERE world_id=$1 AND id=$2),
			EXISTS(SELECT 1 FROM world_terrain_layers l JOIN worlds w ON w.id=l.world_id
			  WHERE l.world_id=$1 AND l.id=$2 AND ` + permission + `)`
		if tx != nil { err = tx.QueryRowContext(ctx, check, worldID, layerID, userID).Scan(&exists,&allowed) } else { err = s.DB.QueryRowContext(ctx, check, worldID, layerID, userID).Scan(&exists,&allowed) }
		if err != nil { return Layer{}, fmt.Errorf("check terrain layer access: %w",err) }
		if !exists { return Layer{}, ErrNotFound }
		if !allowed { return Layer{}, ErrForbidden }
		return Layer{}, ErrNotFound
	}
	if err != nil { return Layer{}, fmt.Errorf("load terrain layer: %w",err) }
	return layer,nil
}

func (s SQLStore) GetLayerChunk(ctx context.Context, userID, worldID, layerID string, chunkX, chunkY int32) (LayerChunk,error) {
	layer,err:=s.getLayerForUser(ctx,nil,userID,worldID,layerID,false)
	if err!=nil{return LayerChunk{},err}
	var chunk LayerChunk
	var encoded []byte
	err=s.DB.QueryRowContext(ctx,`SELECT world_id::text,layer_id::text,chunk_x,chunk_y,
		samples_per_side,chunk_world_size,sample_spacing,height_offsets::text,version
		FROM world_terrain_layer_chunks WHERE world_id=$1 AND layer_id=$2 AND chunk_x=$3 AND chunk_y=$4`,
		worldID,layerID,chunkX,chunkY).Scan(&chunk.WorldID,&chunk.LayerID,&chunk.ChunkX,&chunk.ChunkY,
		&chunk.SamplesPerSide,&chunk.ChunkWorldSize,&chunk.SampleSpacing,&encoded,&chunk.Version)
	if errors.Is(err,sql.ErrNoRows){return LayerChunk{},ErrNotFound}
	if err!=nil{return LayerChunk{},fmt.Errorf("get layer terrain chunk: %w",err)}
	if err:=json.Unmarshal(encoded,&chunk.HeightOffsets);err!=nil{return LayerChunk{},fmt.Errorf("decode layer terrain samples: %w",err)}
	if err:=ValidateLayerChunk(chunk,layer);err!=nil{return LayerChunk{},fmt.Errorf("stored layer terrain chunk is invalid: %w",err)}
	return chunk,nil
}

func (s SQLStore) PutLayerChunk(ctx context.Context,userID,worldID,layerID string,chunkX,chunkY int32,input PutLayerChunkInput)(LayerChunk,error){
	if input.ExpectedVersion>uint64(1)<<63-1{return LayerChunk{},errors.New("expected_version must fit a signed 64-bit integer")}
	tx,err:=s.DB.BeginTx(ctx,nil);if err!=nil{return LayerChunk{},fmt.Errorf("begin layer terrain transaction: %w",err)}
	defer tx.Rollback()
	layer,err:=s.getLayerForUser(ctx,tx,userID,worldID,layerID,true);if err!=nil{return LayerChunk{},err}
	chunk:=LayerChunk{WorldID:worldID,LayerID:layerID,ChunkX:chunkX,ChunkY:chunkY,
		SamplesPerSide:input.SamplesPerSide,ChunkWorldSize:input.ChunkWorldSize,
		SampleSpacing:input.SampleSpacing,HeightOffsets:input.HeightOffsets}
	if err:=ValidateLayerChunk(chunk,layer);err!=nil{return LayerChunk{},err}
	encoded,err:=json.Marshal(input.HeightOffsets);if err!=nil{return LayerChunk{},fmt.Errorf("encode layer terrain samples: %w",err)}
	err=tx.QueryRowContext(ctx,`INSERT INTO world_terrain_layer_chunks(
		world_id,layer_id,chunk_x,chunk_y,samples_per_side,chunk_world_size,sample_spacing,
		height_offsets,version,updated_by,updated_at)
		SELECT $1,$2,$3,$4,$5,$6,$7,$8::jsonb,1,$9,now()
		WHERE ($10=0 OR EXISTS(SELECT 1 FROM world_terrain_layer_chunks current_chunk
		  WHERE current_chunk.world_id=$1 AND current_chunk.layer_id=$2
		    AND current_chunk.chunk_x=$3 AND current_chunk.chunk_y=$4))
		ON CONFLICT(world_id,layer_id,chunk_x,chunk_y) DO UPDATE SET
			samples_per_side=EXCLUDED.samples_per_side,
			chunk_world_size=EXCLUDED.chunk_world_size,
			sample_spacing=EXCLUDED.sample_spacing,
			height_offsets=EXCLUDED.height_offsets,
			version=world_terrain_layer_chunks.version+1,
			updated_by=EXCLUDED.updated_by,updated_at=now()
		WHERE world_terrain_layer_chunks.version=$10
		RETURNING world_id::text,layer_id::text,chunk_x,chunk_y,samples_per_side,
			chunk_world_size,sample_spacing,height_offsets::text,version`,
		worldID,layerID,chunkX,chunkY,input.SamplesPerSide,input.ChunkWorldSize,
		input.SampleSpacing,string(encoded),userID,input.ExpectedVersion).Scan(
		&chunk.WorldID,&chunk.LayerID,&chunk.ChunkX,&chunk.ChunkY,&chunk.SamplesPerSide,
		&chunk.ChunkWorldSize,&chunk.SampleSpacing,new(string),&chunk.Version)
	if errors.Is(err,sql.ErrNoRows){return LayerChunk{},ErrVersionConflict}
	if err!=nil{return LayerChunk{},fmt.Errorf("save layer terrain chunk: %w",err)}
	// The height offsets are already the validated request values. Keep the response
	// independent from PostgreSQL's JSONB whitespace serialization.
	chunk.HeightOffsets=append([]float64(nil),input.HeightOffsets...)
	var afterCommit func()
	if s.LayerEvents != nil {
		afterCommit, err = s.LayerEvents.PersistTerrainLayerMutation(ctx, tx, userID, worldID, layerID,
			"terrain.layer.chunk.updated", "", chunk.Version, chunkX, chunkY)
		if err != nil { return LayerChunk{}, fmt.Errorf("persist layer terrain invalidation event: %w", err) }
	}
	if err:=tx.Commit();err!=nil{return LayerChunk{},fmt.Errorf("commit layer terrain chunk and event: %w",err)}
	if afterCommit != nil { afterCommit() }
	return chunk,nil
}

func validateLayerChunkPath(rChunkX,rChunkY string)(int32,int32,bool){
	x,err:=strconv.ParseInt(rChunkX,10,32);if err!=nil{return 0,0,false}
	y,err:=strconv.ParseInt(rChunkY,10,32);if err!=nil{return 0,0,false}
	return int32(x),int32(y),true
}

