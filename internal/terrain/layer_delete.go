package terrain

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var ErrDefaultLayerCannotDelete = errors.New("the default terrain layer cannot be deleted")

type LayerDeleteStore interface {
	DeleteLayer(ctx context.Context, userID, worldID, layerID string, expectedVersion uint64) error
}

// DeleteLayer removes a non-default layer and all layer-owned terrain/water data.
// The world row serializes this operation with layer creation and makes the
// default-layer check stable. The deletion event is committed atomically with
// the cascade so clients invalidate cached layer resources during replay.
func (s SQLStore) DeleteLayer(ctx context.Context, userID, worldID, layerID string, expectedVersion uint64) error {
	if s.LayerEvents == nil {
		return errors.New("terrain layer event writer is required for deletion")
	}
	if expectedVersion == 0 || expectedVersion > uint64(1)<<63-1 {
		return errors.New("expected_version must be a positive signed 64-bit integer")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return fmt.Errorf("begin terrain layer delete: %w", err) }
	defer tx.Rollback()

	var lockedWorldID string
	err = tx.QueryRowContext(ctx, `SELECT id::text FROM worlds WHERE id=$1 FOR UPDATE`, worldID).Scan(&lockedWorldID)
	if errors.Is(err, sql.ErrNoRows) { return ErrNotFound }
	if err != nil { return fmt.Errorf("lock world for terrain layer deletion: %w", err) }

	var current Layer
	err = tx.QueryRowContext(ctx, `
		SELECT l.id::text,l.world_id::text,l.name,l.reference_elevation_m,
		       l.min_height_offset_m,l.max_height_offset_m,l.version
		FROM world_terrain_layers l
		JOIN worlds w ON w.id=l.world_id
		WHERE l.world_id=$1 AND l.id=$2 AND (
			w.owner_user_id=$3 OR EXISTS (
				SELECT 1 FROM world_memberships m
				WHERE m.world_id=w.id AND m.user_id=$3
				  AND (m.membership_role IN ('owner','admin') OR
				       (w.lifecycle_state='active' AND m.membership_role='editor'))
			)
		)
		FOR UPDATE OF l
	`, worldID, layerID, userID).Scan(&current.ID,&current.WorldID,&current.Name,
		&current.ReferenceElevationM,&current.MinHeightOffsetM,&current.MaxHeightOffsetM,&current.Version)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if checkErr := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM world_terrain_layers WHERE world_id=$1 AND id=$2)`, worldID, layerID).Scan(&exists); checkErr != nil {
			return fmt.Errorf("check terrain layer delete access: %w", checkErr)
		}
		if !exists { return ErrNotFound }
		return ErrForbidden
	}
	if err != nil { return fmt.Errorf("lock terrain layer for deletion: %w", err) }

	var isDefault bool
	if err := tx.QueryRowContext(ctx, `
		SELECT l.id=$2
		FROM world_terrain_layers l
		WHERE l.world_id=$1
		ORDER BY l.created_at,l.id
		LIMIT 1
	`, worldID, layerID).Scan(&isDefault); err != nil {
		return fmt.Errorf("identify default terrain layer: %w", err)
	}
	if isDefault { return ErrDefaultLayerCannotDelete }
	if current.Version != expectedVersion { return ErrVersionConflict }

	result, err := tx.ExecContext(ctx, `
		DELETE FROM world_terrain_layers
		WHERE world_id=$1 AND id=$2 AND version=$3
	`, worldID, layerID, expectedVersion)
	if err != nil { return fmt.Errorf("delete terrain layer and dependent resources: %w", err) }
	affected, err := result.RowsAffected()
	if err != nil { return fmt.Errorf("check deleted terrain layer: %w", err) }
	if affected != 1 { return ErrVersionConflict }

	var afterCommit func()
	if s.LayerEvents != nil {
		afterCommit, err = s.LayerEvents.PersistTerrainLayerMutation(ctx, tx, userID, worldID, layerID,
			"terrain.layer.deleted", layerID, expectedVersion+1, 0, 0)
		if err != nil { return fmt.Errorf("persist terrain layer deleted event: %w", err) }
	}
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit terrain layer deletion and event: %w", err) }
	if afterCommit != nil { afterCommit() }
	return nil
}
