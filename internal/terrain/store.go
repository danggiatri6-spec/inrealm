package terrain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

var (
	ErrNotFound  = errors.New("terrain chunk not found")
	ErrForbidden = errors.New("terrain chunk access denied")
	ErrVersionConflict = errors.New("terrain chunk version conflict")
	ErrLegacyLayerConflict = errors.New("legacy terrain write conflicts with a newer layer-aware edit")
)

type SQLStore struct {
	DB *sql.DB
	LayerEvents LayerEventWriter
}

type rowScanner interface {
	Scan(...any) error
}

func scanChunk(row rowScanner) (Chunk, error) {
	var chunk Chunk
	var elevationsJSON []byte
	err := row.Scan(
		&chunk.WorldID,
		&chunk.ChunkX,
		&chunk.ChunkY,
		&chunk.SamplesPerSide,
		&chunk.ChunkWorldSize,
		&chunk.SampleSpacing,
		&elevationsJSON,
		&chunk.Version,
		&chunk.UpdatedAt,
	)
	if err != nil {
		return Chunk{}, err
	}
	if err := json.Unmarshal(elevationsJSON, &chunk.Elevations); err != nil {
		return Chunk{}, fmt.Errorf("decode stored terrain elevations: %w", err)
	}
	return chunk, nil
}

const chunkSelectColumns = `c.world_id::text, c.chunk_x, c.chunk_y, c.samples_per_side,
	c.chunk_world_size, c.sample_spacing, c.elevations::text, c.version, c.updated_at`

const chunkReturningColumns = `world_id::text, chunk_x, chunk_y, samples_per_side,
	chunk_world_size, sample_spacing, elevations::text, version, updated_at`

func (s SQLStore) GetChunk(
	ctx context.Context,
	userID, worldID string,
	chunkX, chunkY int32,
) (Chunk, error) {
	query := `
		SELECT ` + chunkSelectColumns + `
		FROM world_terrain_chunks c
		JOIN worlds w ON w.id = c.world_id
		WHERE c.world_id = $1 AND c.chunk_x = $3 AND c.chunk_y = $4
		  AND (
			w.owner_user_id = $2 OR
			(w.visibility = 'public' AND w.lifecycle_state = 'active') OR
			EXISTS (
				SELECT 1 FROM world_memberships m
				WHERE m.world_id = w.id AND m.user_id = $2
				  AND (w.lifecycle_state = 'active' OR m.membership_role IN ('owner', 'admin'))
			)
		  )
	`
	chunk, err := scanChunk(s.DB.QueryRowContext(ctx, query, worldID, userID, chunkX, chunkY))
	if errors.Is(err, sql.ErrNoRows) {
		return Chunk{}, ErrNotFound
	}
	if err != nil {
		return Chunk{}, fmt.Errorf("get terrain chunk: %w", err)
	}
	return chunk, nil
}

func (s SQLStore) PutChunk(
	ctx context.Context,
	userID, worldID string,
	chunkX, chunkY int32,
	input PutChunkInput,
) (Chunk, error) {
	return s.PutChunkWithEvent(ctx, userID, worldID, chunkX, chunkY, input, nil)
}

func (s SQLStore) PutChunkWithEvent(
	ctx context.Context,
	userID, worldID string,
	chunkX, chunkY int32,
	input PutChunkInput,
	writer ChunkEventWriter,
) (Chunk, error) {
	if err := validateChunkInput(input); err != nil { return Chunk{}, err }
	elevationsJSON, err := json.Marshal(input.Elevations)
	if err != nil {
		return Chunk{}, fmt.Errorf("encode terrain elevations: %w", err)
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Chunk{}, fmt.Errorf("begin terrain chunk transaction: %w", err)
	}
	defer tx.Rollback()

	query := `
		INSERT INTO world_terrain_chunks (
			world_id, chunk_x, chunk_y, samples_per_side,
			chunk_world_size, sample_spacing, elevations, version, updated_by
		)
		SELECT w.id, $3, $4, $5, $6, $7, $8::jsonb, 1, $9
		FROM worlds w
		WHERE w.id = $1 AND (
			$10 = 0 OR EXISTS (
				SELECT 1 FROM world_terrain_chunks current_chunk
				WHERE current_chunk.world_id = w.id
				  AND current_chunk.chunk_x = $3 AND current_chunk.chunk_y = $4
				  AND current_chunk.version = $10
			)
		) AND (
			w.owner_user_id = $2 OR
			EXISTS (
				SELECT 1 FROM world_memberships m
				WHERE m.world_id = w.id AND m.user_id = $2
				  AND (
					m.membership_role IN ('owner', 'admin') OR
					(w.lifecycle_state = 'active' AND m.membership_role = 'editor')
				  )
			)
		)
		ON CONFLICT (world_id, chunk_x, chunk_y) DO UPDATE SET
			samples_per_side = EXCLUDED.samples_per_side,
			chunk_world_size = EXCLUDED.chunk_world_size,
			sample_spacing = EXCLUDED.sample_spacing,
			elevations = EXCLUDED.elevations,
			version = world_terrain_chunks.version + 1,
			updated_by = EXCLUDED.updated_by,
			updated_at = now()
		WHERE world_terrain_chunks.version = $10
		RETURNING ` + chunkReturningColumns
	chunk, err := scanChunk(tx.QueryRowContext(ctx, query,
		worldID, userID, chunkX, chunkY, input.SamplesPerSide,
		input.ChunkWorldSize, input.SampleSpacing, string(elevationsJSON), userID, input.ExpectedVersion))
	if errors.Is(err, sql.ErrNoRows) {
		var exists, allowed bool
		if checkErr := tx.QueryRowContext(ctx, `
			SELECT
				EXISTS(SELECT 1 FROM worlds WHERE id = $1),
				EXISTS(
					SELECT 1 FROM worlds w
					WHERE w.id = $1 AND (
						w.owner_user_id = $2 OR
						EXISTS (
							SELECT 1 FROM world_memberships m
							WHERE m.world_id = w.id AND m.user_id = $2
							  AND (
								m.membership_role IN ('owner', 'admin') OR
								(w.lifecycle_state = 'active' AND m.membership_role = 'editor')
							  )
						)
					)
				)
		`, worldID, userID).Scan(&exists, &allowed); checkErr != nil {
			return Chunk{}, fmt.Errorf("check terrain write permission after conflict: %w", checkErr)
		}
		if !exists {
			return Chunk{}, ErrNotFound
		}
		if !allowed {
			return Chunk{}, ErrForbidden
		}
		return Chunk{}, ErrVersionConflict
	}
	if err != nil {
		return Chunk{}, fmt.Errorf("save terrain chunk: %w", err)
	}

	// Keep the legacy Terrain endpoint and the new layer-aware model consistent.
	// Until the Viewer/API migration is complete, legacy writes target the World's
	// default layer (reference elevation 0 m) in the same transaction.
	// The legacy table and layer-aware table have independent version domains.
	// Never copy the legacy version into the layer row: a Viewer may have edited
	// the default layer through the new API since the last legacy write.
	var defaultLayerID string
	var defaultLayerChunkVersion uint64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_terrain_layer_chunks (
			world_id, layer_id, chunk_x, chunk_y, samples_per_side,
			chunk_world_size, sample_spacing, height_offsets, version, legacy_source_version, updated_by, updated_at
		)
		SELECT $1, l.id, $2, $3, $4, $5, $6, $7::jsonb, 1, $8, $9, now()
		FROM world_terrain_layers l
		WHERE l.world_id = $1
		ORDER BY l.created_at, l.id
		LIMIT 1
		ON CONFLICT (world_id, layer_id, chunk_x, chunk_y) DO UPDATE SET
			samples_per_side = EXCLUDED.samples_per_side,
			chunk_world_size = EXCLUDED.chunk_world_size,
			sample_spacing = EXCLUDED.sample_spacing,
			height_offsets = EXCLUDED.height_offsets,
			version = world_terrain_layer_chunks.version + 1,
			legacy_source_version = EXCLUDED.legacy_source_version,
			updated_by = EXCLUDED.updated_by,
			updated_at = now()
		WHERE world_terrain_layer_chunks.legacy_source_version = world_terrain_layer_chunks.version
		RETURNING layer_id::text, version
	`, worldID, chunkX, chunkY, input.SamplesPerSide,
		input.ChunkWorldSize, input.SampleSpacing, string(elevationsJSON), chunk.Version, userID).
		Scan(&defaultLayerID, &defaultLayerChunkVersion)
	if errors.Is(err, sql.ErrNoRows) {
		var layerExists bool
		if checkErr := tx.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM world_terrain_layers
				WHERE world_id = $1
				ORDER BY created_at, id
				LIMIT 1
			)
		`, worldID).Scan(&layerExists); checkErr != nil {
			return Chunk{}, fmt.Errorf("check default terrain layer after bridge conflict: %w", checkErr)
		}
		if !layerExists {
			return Chunk{}, fmt.Errorf("default terrain layer is missing for world %s", worldID)
		}
		return Chunk{}, ErrLegacyLayerConflict
	}
	if err != nil {
		return Chunk{}, fmt.Errorf("mirror legacy terrain chunk into default layer: %w", err)
	}

	// Keep layer-aware clients coherent even when a legacy SL endpoint performs
	// the mutation. The invalidation event shares this transaction with both
	// terrain representations and uses the layer-specific monotonic version.
	var layerAfterCommit func()
	if s.LayerEvents != nil {
		layerAfterCommit, err = s.LayerEvents.PersistTerrainLayerMutation(
			ctx, tx, userID, worldID, defaultLayerID,
			"terrain.layer.chunk.updated", "", defaultLayerChunkVersion, chunkX, chunkY,
		)
		if err != nil {
			return Chunk{}, fmt.Errorf("persist default-layer terrain invalidation event: %w", err)
		}
	}

	var afterCommit func()
	if writer != nil {
		afterCommit, err = writer.PersistTerrainChunkUpdated(ctx, tx, userID, chunk.WorldID, chunk.ChunkX, chunk.ChunkY, chunk.Version, chunk.SamplesPerSide, chunk.ChunkWorldSize, chunk.SampleSpacing)
		if err != nil {
			return Chunk{}, fmt.Errorf("persist terrain update event: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Chunk{}, fmt.Errorf("commit terrain chunk and event: %w", err)
	}
	if afterCommit != nil {
		afterCommit()
	}
	if layerAfterCommit != nil {
		layerAfterCommit()
	}
	return chunk, nil
}
