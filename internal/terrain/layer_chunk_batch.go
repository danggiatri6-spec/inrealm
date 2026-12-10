package terrain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	MaxTerrainChunkBatchWidth = 8
	MaxTerrainChunkBatchCount = MaxTerrainChunkBatchWidth * MaxTerrainChunkBatchWidth
)

type LayerChunkBatchStore interface {
	GetLayerChunks(ctx context.Context, userID, worldID, layerID string, minX, maxX, minY, maxY int32) ([]LayerChunk, error)
}

func ValidateLayerChunkBatchBounds(minX, maxX, minY, maxY int32) error {
	if minX > maxX || minY > maxY {
		return errors.New("minimum chunk coordinates must not exceed maximum coordinates")
	}
	width := int64(maxX) - int64(minX) + 1
	height := int64(maxY) - int64(minY) + 1
	if width > MaxTerrainChunkBatchWidth || height > MaxTerrainChunkBatchWidth || width*height > MaxTerrainChunkBatchCount {
		return fmt.Errorf("chunk batch must cover no more than %d by %d coordinates", MaxTerrainChunkBatchWidth, MaxTerrainChunkBatchWidth)
	}
	return nil
}

// GetLayerChunks reads a bounded rectangular region in one repeatable-read
// transaction. Missing chunks are omitted; callers use the manifest to decide
// which coordinates should exist and compare returned per-chunk versions.
func (s SQLStore) GetLayerChunks(ctx context.Context, userID, worldID, layerID string, minX, maxX, minY, maxY int32) ([]LayerChunk, error) {
	if err := ValidateLayerChunkBatchBounds(minX, maxX, minY, maxY); err != nil {
		return nil, err
	}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin terrain chunk batch read: %w", err)
	}
	defer tx.Rollback()
	layer, err := s.getLayerForUser(ctx, tx, userID, worldID, layerID, false)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT world_id::text,layer_id::text,chunk_x,chunk_y,samples_per_side,
		       chunk_world_size,sample_spacing,height_offsets::text,version
		FROM world_terrain_layer_chunks
		WHERE world_id=$1 AND layer_id=$2
		  AND chunk_x BETWEEN $3 AND $4 AND chunk_y BETWEEN $5 AND $6
		ORDER BY chunk_y,chunk_x
	`, worldID, layerID, minX, maxX, minY, maxY)
	if err != nil {
		return nil, fmt.Errorf("query terrain chunk batch: %w", err)
	}
	items := make([]LayerChunk, 0)
	for rows.Next() {
		var item LayerChunk
		var encoded []byte
		if err := rows.Scan(&item.WorldID,&item.LayerID,&item.ChunkX,&item.ChunkY,
			&item.SamplesPerSide,&item.ChunkWorldSize,&item.SampleSpacing,&encoded,&item.Version); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan terrain chunk batch: %w", err)
		}
		if err := json.Unmarshal(encoded, &item.HeightOffsets); err != nil {
			rows.Close()
			return nil, fmt.Errorf("decode terrain chunk batch samples: %w", err)
		}
		if err := ValidateLayerChunk(item, layer); err != nil {
			rows.Close()
			return nil, fmt.Errorf("stored terrain chunk is invalid: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate terrain chunk batch: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close terrain chunk batch rows: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit terrain chunk batch read: %w", err)
	}
	return items, nil
}
