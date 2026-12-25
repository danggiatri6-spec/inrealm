package terrain

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const (
	MaxTerrainManifestChunks = 4096
	MaxTerrainManifestWaterBodies = 4096
)

var ErrTerrainManifestTooLarge = errors.New("terrain manifest exceeds the supported resource limit")

type TerrainChunkManifest struct {
	ChunkX int32 `json:"chunk_x"`
	ChunkY int32 `json:"chunk_y"`
	SamplesPerSide uint32 `json:"samples_per_side"`
	ChunkWorldSize float64 `json:"chunk_world_size"`
	SampleSpacing float64 `json:"sample_spacing"`
	Version uint64 `json:"version"`
}

type TerrainWaterBodyManifest struct {
	ID string `json:"id"`
	Type WaterType `json:"water_type"`
	Name string `json:"name"`
	Version uint64 `json:"version"`
}

type TerrainLayerManifest struct {
	Layer Layer `json:"layer"`
	WaterConfig WaterConfig `json:"water_config"`
	Chunks []TerrainChunkManifest `json:"chunks"`
	WaterBodies []TerrainWaterBodyManifest `json:"water_bodies"`
}

type TerrainManifest struct {
	WorldID string `json:"world_id"`
	GeneratedAt time.Time `json:"generated_at"`
	Layers []TerrainLayerManifest `json:"layers"`
}

type TerrainManifestStore interface {
	GetTerrainManifest(ctx context.Context, userID, worldID string) (TerrainManifest, error)
}

// GetTerrainManifest captures layer metadata, water configuration, chunk
// revisions, and water-body revisions in one repeatable-read transaction.
// It intentionally omits height samples and water geometry; clients fetch
// only changed chunks and changed water-body resources after comparing versions.
func (s SQLStore) GetTerrainManifest(ctx context.Context, userID, worldID string) (TerrainManifest, error) {
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return TerrainManifest{}, fmt.Errorf("begin terrain manifest snapshot: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
		SELECT l.id::text, l.world_id::text, l.name, l.reference_elevation_m,
		       l.min_height_offset_m, l.max_height_offset_m, l.version
		FROM world_terrain_layers l
		JOIN worlds w ON w.id=l.world_id
		WHERE l.world_id=$1 AND (
			w.owner_user_id=$2 OR
			(w.visibility='public' AND w.lifecycle_state='active') OR
			EXISTS(SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$2
			  AND (w.lifecycle_state='active' OR m.membership_role IN ('owner','admin')))
		)
		ORDER BY l.created_at,l.id
	`, worldID, userID)
	if err != nil {
		return TerrainManifest{}, fmt.Errorf("query visible terrain layers: %w", err)
	}
	layers := make([]Layer, 0)
	for rows.Next() {
		var layer Layer
		if err := rows.Scan(&layer.ID, &layer.WorldID, &layer.Name, &layer.ReferenceElevationM,
			&layer.MinHeightOffsetM, &layer.MaxHeightOffsetM, &layer.Version); err != nil {
			rows.Close()
			return TerrainManifest{}, fmt.Errorf("scan terrain manifest layer: %w", err)
		}
		layers = append(layers, layer)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return TerrainManifest{}, fmt.Errorf("iterate terrain manifest layers: %w", err)
	}
	if err := rows.Close(); err != nil {
		return TerrainManifest{}, fmt.Errorf("close terrain manifest layer rows: %w", err)
	}
	if len(layers) == 0 {
		var exists, allowed bool
		if err := tx.QueryRowContext(ctx, `
			SELECT EXISTS(SELECT 1 FROM worlds WHERE id=$1),
			       EXISTS(SELECT 1 FROM worlds w WHERE w.id=$1 AND (
			         w.owner_user_id=$2 OR
			         (w.visibility='public' AND w.lifecycle_state='active') OR
			         EXISTS(SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$2
			           AND (w.lifecycle_state='active' OR m.membership_role IN ('owner','admin')))
			       ))
		`, worldID, userID).Scan(&exists, &allowed); err != nil {
			return TerrainManifest{}, fmt.Errorf("check terrain manifest visibility: %w", err)
		}
		if !exists {
			return TerrainManifest{}, ErrNotFound
		}
		if !allowed {
			return TerrainManifest{}, ErrForbidden
		}
	}

	manifest := TerrainManifest{WorldID: worldID, Layers: make([]TerrainLayerManifest, 0, len(layers))}
	totalChunks, totalWaterBodies := 0, 0
	for _, layer := range layers {
		// Lock each layer row against concurrent metadata edits for the life of
		// this snapshot. The repeatable-read transaction also fixes child rows.
		lockedLayer, err := s.getLayerForUser(ctx, tx, userID, worldID, layer.ID, false)
		if err != nil {
			return TerrainManifest{}, err
		}
		item := TerrainLayerManifest{
			Layer: lockedLayer,
			Chunks: make([]TerrainChunkManifest, 0),
			WaterBodies: make([]TerrainWaterBodyManifest, 0),
		}
		err = tx.QueryRowContext(ctx, `
			SELECT world_id::text,layer_id::text,surface_elevation_m,water_config_version
			FROM world_terrain_layer_water WHERE world_id=$1 AND layer_id=$2
		`, worldID, layer.ID).Scan(&item.WaterConfig.WorldID, &item.WaterConfig.LayerID,
			&item.WaterConfig.SurfaceElevationM, &item.WaterConfig.WaterConfigVersion)
		if errors.Is(err, sql.ErrNoRows) {
			return TerrainManifest{}, fmt.Errorf("terrain layer %s has no water configuration", layer.ID)
		}
		if err != nil {
			return TerrainManifest{}, fmt.Errorf("read terrain layer water configuration: %w", err)
		}

		chunkRows, err := tx.QueryContext(ctx, `
			SELECT chunk_x,chunk_y,samples_per_side,chunk_world_size,sample_spacing,version
			FROM world_terrain_layer_chunks WHERE world_id=$1 AND layer_id=$2
			ORDER BY chunk_y,chunk_x LIMIT $3
		`, worldID, layer.ID, MaxTerrainManifestChunks+1)
		if err != nil {
			return TerrainManifest{}, fmt.Errorf("query terrain chunk manifest: %w", err)
		}
		for chunkRows.Next() {
			var chunk TerrainChunkManifest
			if err := chunkRows.Scan(&chunk.ChunkX,&chunk.ChunkY,&chunk.SamplesPerSide,
				&chunk.ChunkWorldSize,&chunk.SampleSpacing,&chunk.Version); err != nil {
				chunkRows.Close()
				return TerrainManifest{}, fmt.Errorf("scan terrain chunk manifest: %w", err)
			}
			item.Chunks = append(item.Chunks, chunk)
			totalChunks++
			if totalChunks > MaxTerrainManifestChunks {
				chunkRows.Close()
				return TerrainManifest{}, ErrTerrainManifestTooLarge
			}
		}
		if err := chunkRows.Err(); err != nil {
			chunkRows.Close()
			return TerrainManifest{}, fmt.Errorf("iterate terrain chunk manifest: %w", err)
		}
		if err := chunkRows.Close(); err != nil {
			return TerrainManifest{}, fmt.Errorf("close terrain chunk manifest rows: %w", err)
		}

		bodyRows, err := tx.QueryContext(ctx, `
			SELECT id::text,water_type,name,version
			FROM world_water_bodies WHERE world_id=$1 AND layer_id=$2
			ORDER BY water_type,name,id LIMIT $3
		`, worldID, layer.ID, MaxTerrainManifestWaterBodies+1)
		if err != nil {
			return TerrainManifest{}, fmt.Errorf("query water body manifest: %w", err)
		}
		for bodyRows.Next() {
			var body TerrainWaterBodyManifest
			if err := bodyRows.Scan(&body.ID,&body.Type,&body.Name,&body.Version); err != nil {
				bodyRows.Close()
				return TerrainManifest{}, fmt.Errorf("scan water body manifest: %w", err)
			}
			item.WaterBodies = append(item.WaterBodies, body)
			totalWaterBodies++
			if totalWaterBodies > MaxTerrainManifestWaterBodies {
				bodyRows.Close()
				return TerrainManifest{}, ErrTerrainManifestTooLarge
			}
		}
		if err := bodyRows.Err(); err != nil {
			bodyRows.Close()
			return TerrainManifest{}, fmt.Errorf("iterate water body manifest: %w", err)
		}
		if err := bodyRows.Close(); err != nil {
			return TerrainManifest{}, fmt.Errorf("close water body manifest rows: %w", err)
		}
		manifest.Layers = append(manifest.Layers, item)
	}
	if err := tx.QueryRowContext(ctx, "SELECT now()").Scan(&manifest.GeneratedAt); err != nil {
		return TerrainManifest{}, fmt.Errorf("timestamp terrain manifest: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return TerrainManifest{}, fmt.Errorf("commit terrain manifest snapshot: %w", err)
	}
	return manifest, nil
}
