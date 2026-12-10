package terrain

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type LayerStore interface {
	ListLayers(ctx context.Context, userID, worldID string) ([]Layer, error)
	CreateLayer(ctx context.Context, userID, worldID string, input CreateLayerInput) (Layer, error)
	GetWaterConfig(ctx context.Context, userID, worldID, layerID string) (WaterConfig, error)
	PutWaterConfig(ctx context.Context, userID, worldID, layerID string, expectedVersion uint64, surfaceElevationM float64) (WaterConfig, error)
	DeleteLayer(ctx context.Context, userID, worldID, layerID string, expectedVersion uint64) error
}

func (s SQLStore) ListLayers(ctx context.Context, userID, worldID string) ([]Layer, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT l.id::text, l.world_id::text, l.name, l.reference_elevation_m,
		       l.min_height_offset_m, l.max_height_offset_m, l.version
		FROM world_terrain_layers l
		JOIN worlds w ON w.id = l.world_id
		WHERE l.world_id = $1 AND (
			w.owner_user_id = $2 OR
			(w.visibility = 'public' AND w.lifecycle_state = 'active') OR
			EXISTS (
				SELECT 1 FROM world_memberships m
				WHERE m.world_id = w.id AND m.user_id = $2
				  AND (w.lifecycle_state = 'active' OR m.membership_role IN ('owner', 'admin'))
			)
		)
		ORDER BY l.created_at, l.id
	`, worldID, userID)
	if err != nil { return nil, fmt.Errorf("list terrain layers: %w", err) }
	defer rows.Close()
	items := make([]Layer, 0)
	for rows.Next() {
		var item Layer
		if err := rows.Scan(&item.ID, &item.WorldID, &item.Name, &item.ReferenceElevationM,
			&item.MinHeightOffsetM, &item.MaxHeightOffsetM, &item.Version); err != nil {
			return nil, fmt.Errorf("scan terrain layer: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil { return nil, fmt.Errorf("iterate terrain layers: %w", err) }
	if len(items) == 0 {
		var exists bool
		var allowed bool
		if err := s.DB.QueryRowContext(ctx, `
			SELECT EXISTS(SELECT 1 FROM worlds WHERE id=$1),
			       EXISTS(SELECT 1 FROM worlds w WHERE w.id=$1 AND (
			         w.owner_user_id=$2 OR
			         (w.visibility='public' AND w.lifecycle_state='active') OR
			         EXISTS(SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$2
			           AND (w.lifecycle_state='active' OR m.membership_role IN ('owner','admin')))
			       ))
		`, worldID, userID).Scan(&exists, &allowed); err != nil {
			return nil, fmt.Errorf("check terrain layer visibility: %w", err)
		}
		if !exists { return nil, ErrNotFound }
		if !allowed { return nil, ErrForbidden }
	}
	return items, nil
}

func (s SQLStore) CreateLayer(ctx context.Context, userID, worldID string, input CreateLayerInput) (Layer, error) {
	if err := ValidateCreateLayerInput(input); err != nil { return Layer{}, err }
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return Layer{}, fmt.Errorf("begin terrain layer create transaction: %w", err) }
	defer tx.Rollback()

	// Serialize layer creation per World so concurrent requests cannot both
	// observe a count below the 32-layer limit and exceed it.
	var lockedWorldID string
	if err := tx.QueryRowContext(ctx, `SELECT id::text FROM worlds WHERE id=$1 FOR UPDATE`, worldID).Scan(&lockedWorldID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Layer{}, ErrNotFound
		}
		return Layer{}, fmt.Errorf("lock world for terrain layer creation: %w", err)
	}

	var item Layer
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_terrain_layers (
			world_id, name, reference_elevation_m, min_height_offset_m, max_height_offset_m
		)
		SELECT w.id, $3, $4, $5, $6
		FROM worlds w
		WHERE w.id=$1 AND (
			w.owner_user_id=$2 OR EXISTS (
				SELECT 1 FROM world_memberships m
				WHERE m.world_id=w.id AND m.user_id=$2
				  AND (m.membership_role IN ('owner','admin') OR
				       (w.lifecycle_state='active' AND m.membership_role='editor'))
			)
		)
		AND (SELECT count(*) FROM world_terrain_layers WHERE world_id=w.id) < 32
		RETURNING id::text, world_id::text, name, reference_elevation_m,
		          min_height_offset_m, max_height_offset_m, version
	`, worldID, userID, input.Name, input.ReferenceElevationM,
		input.MinHeightOffsetM, input.MaxHeightOffsetM).Scan(
		&item.ID, &item.WorldID, &item.Name, &item.ReferenceElevationM,
		&item.MinHeightOffsetM, &item.MaxHeightOffsetM, &item.Version)
	if errors.Is(err, sql.ErrNoRows) {
		var exists, allowed bool
		if checkErr := tx.QueryRowContext(ctx, `
			SELECT EXISTS(SELECT 1 FROM worlds WHERE id=$1),
			       EXISTS(SELECT 1 FROM worlds w WHERE w.id=$1 AND (
			         w.owner_user_id=$2 OR EXISTS(SELECT 1 FROM world_memberships m
			           WHERE m.world_id=w.id AND m.user_id=$2
			             AND (m.membership_role IN ('owner','admin') OR
			                  (w.lifecycle_state='active' AND m.membership_role='editor')))
			       ))
		`, worldID, userID).Scan(&exists, &allowed); checkErr != nil {
			return Layer{}, fmt.Errorf("check terrain layer create permission: %w", checkErr)
		}
		if !exists { return Layer{}, ErrNotFound }
		if !allowed { return Layer{}, ErrForbidden }
		return Layer{}, errors.New("world has reached the maximum of 32 terrain layers")
	}
	if err != nil { return Layer{}, fmt.Errorf("create terrain layer: %w", err) }

	var afterCommit func()
	if s.LayerEvents != nil {
		afterCommit, err = s.LayerEvents.PersistTerrainLayerMutation(ctx, tx, userID, worldID, item.ID,
			"terrain.layer.created", item.ID, item.Version, 0, 0)
		if err != nil { return Layer{}, fmt.Errorf("persist terrain layer created event: %w", err) }
	}
	if err := tx.Commit(); err != nil { return Layer{}, fmt.Errorf("commit terrain layer and event: %w", err) }
	if afterCommit != nil { afterCommit() }
	return item, nil
}

func (s SQLStore) GetWaterConfig(ctx context.Context, userID, worldID, layerID string) (WaterConfig, error) {
	var item WaterConfig
	err := s.DB.QueryRowContext(ctx, `
		SELECT wc.world_id::text, wc.layer_id::text, wc.surface_elevation_m, wc.water_config_version
		FROM world_terrain_layer_water wc
		JOIN world_terrain_layers l ON l.id=wc.layer_id AND l.world_id=wc.world_id
		JOIN worlds w ON w.id=l.world_id
		WHERE wc.world_id=$1 AND wc.layer_id=$2 AND (
			w.owner_user_id=$3 OR (w.visibility='public' AND w.lifecycle_state='active') OR
			EXISTS(SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$3
			  AND (w.lifecycle_state='active' OR m.membership_role IN ('owner','admin')))
		)
	`, worldID, layerID, userID).Scan(&item.WorldID, &item.LayerID, &item.SurfaceElevationM, &item.WaterConfigVersion)
	if errors.Is(err, sql.ErrNoRows) {
		var exists, allowed bool
		if checkErr := s.DB.QueryRowContext(ctx, `
			SELECT EXISTS(SELECT 1 FROM world_terrain_layers WHERE world_id=$1 AND id=$2),
			       EXISTS(SELECT 1 FROM world_terrain_layers l JOIN worlds w ON w.id=l.world_id
			         WHERE l.world_id=$1 AND l.id=$2 AND (
			           w.owner_user_id=$3 OR (w.visibility='public' AND w.lifecycle_state='active') OR
			           EXISTS(SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$3
			             AND (w.lifecycle_state='active' OR m.membership_role IN ('owner','admin')))
			         ))
		`, worldID, layerID, userID).Scan(&exists, &allowed); checkErr != nil {
			return WaterConfig{}, fmt.Errorf("check water config access: %w", checkErr)
		}
		if !exists { return WaterConfig{}, ErrNotFound }
		if !allowed { return WaterConfig{}, ErrForbidden }
		return WaterConfig{}, ErrNotFound
	}
	if err != nil { return WaterConfig{}, fmt.Errorf("get terrain layer water config: %w", err) }
	return item, nil
}

func (s SQLStore) PutWaterConfig(ctx context.Context, userID, worldID, layerID string, expectedVersion uint64, surfaceElevationM float64) (WaterConfig, error) {
	if !finite(surfaceElevationM) { return WaterConfig{}, errors.New("surface_elevation_m must be finite") }
	if expectedVersion > uint64(1)<<63-1 { return WaterConfig{}, errors.New("expected_version must fit a signed 64-bit integer") }
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return WaterConfig{}, fmt.Errorf("begin water config transaction: %w", err) }
	defer tx.Rollback()

	var item WaterConfig
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_terrain_layer_water (world_id, layer_id, surface_elevation_m, water_config_version, updated_by)
		SELECT l.world_id, l.id, $4, 1, $3
		FROM world_terrain_layers l JOIN worlds w ON w.id=l.world_id
		WHERE l.world_id=$1 AND l.id=$2
		  AND ($5=0 OR EXISTS(SELECT 1 FROM world_terrain_layer_water current_water
		    WHERE current_water.world_id=l.world_id AND current_water.layer_id=l.id)) AND (
			w.owner_user_id=$3 OR EXISTS(SELECT 1 FROM world_memberships m
			  WHERE m.world_id=w.id AND m.user_id=$3
			    AND (m.membership_role IN ('owner','admin') OR
			         (w.lifecycle_state='active' AND m.membership_role='editor')))
		)
		ON CONFLICT (world_id, layer_id) DO UPDATE SET
			surface_elevation_m=EXCLUDED.surface_elevation_m,
			water_config_version=world_terrain_layer_water.water_config_version+1,
			updated_by=EXCLUDED.updated_by, updated_at=now()
		WHERE world_terrain_layer_water.water_config_version=$5
		RETURNING world_id::text, layer_id::text, surface_elevation_m, water_config_version
	`, worldID, layerID, userID, surfaceElevationM, expectedVersion).Scan(
		&item.WorldID, &item.LayerID, &item.SurfaceElevationM, &item.WaterConfigVersion)
	if errors.Is(err, sql.ErrNoRows) {
		var exists, allowed bool
		if checkErr := tx.QueryRowContext(ctx, `
			SELECT EXISTS(SELECT 1 FROM world_terrain_layers WHERE world_id=$1 AND id=$2),
			       EXISTS(SELECT 1 FROM world_terrain_layers l JOIN worlds w ON w.id=l.world_id
			         WHERE l.world_id=$1 AND l.id=$2 AND (
			           w.owner_user_id=$3 OR EXISTS(SELECT 1 FROM world_memberships m
			             WHERE m.world_id=w.id AND m.user_id=$3
			               AND (m.membership_role IN ('owner','admin') OR
			                    (w.lifecycle_state='active' AND m.membership_role='editor')))
			         ))
		`, worldID, layerID, userID).Scan(&exists, &allowed); checkErr != nil {
			return WaterConfig{}, fmt.Errorf("check water config write permission: %w", checkErr)
		}
		if !exists { return WaterConfig{}, ErrNotFound }
		if !allowed { return WaterConfig{}, ErrForbidden }
		return WaterConfig{}, ErrVersionConflict
	}
	if err != nil { return WaterConfig{}, fmt.Errorf("save terrain layer water config: %w", err) }

	var afterCommit func()
	if s.LayerEvents != nil {
		afterCommit, err = s.LayerEvents.PersistTerrainLayerMutation(ctx, tx, userID, worldID, layerID,
			"terrain.layer.water.updated", "", item.WaterConfigVersion, 0, 0)
		if err != nil { return WaterConfig{}, fmt.Errorf("persist water config invalidation event: %w", err) }
	}
	if err := tx.Commit(); err != nil { return WaterConfig{}, fmt.Errorf("commit water config and event: %w", err) }
	if afterCommit != nil { afterCommit() }
	return item, nil
}
