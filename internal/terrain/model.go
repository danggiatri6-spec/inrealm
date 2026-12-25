package terrain

import (
	"context"
	"database/sql"
	"time"
)

type Chunk struct {
	WorldID         string    `json:"world_id"`
	ChunkX          int32     `json:"chunk_x"`
	ChunkY          int32     `json:"chunk_y"`
	SamplesPerSide  uint32    `json:"samples_per_side"`
	ChunkWorldSize  float64   `json:"chunk_world_size"`
	SampleSpacing   float64   `json:"sample_spacing"`
	Elevations      []float64 `json:"elevations"`
	Version         uint64    `json:"version"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type PutChunkInput struct {
	ExpectedVersion uint64    `json:"expected_version"`
	SamplesPerSide uint32    `json:"samples_per_side"`
	ChunkWorldSize float64   `json:"chunk_world_size"`
	SampleSpacing  float64   `json:"sample_spacing"`
	Elevations     []float64 `json:"elevations"`
}

type Store interface {
	GetChunk(ctx context.Context, userID, worldID string, chunkX, chunkY int32) (Chunk, error)
	PutChunk(ctx context.Context, userID, worldID string, chunkX, chunkY int32, input PutChunkInput) (Chunk, error)
}

type ChunkEventWriter interface {
	PersistTerrainChunkUpdated(ctx context.Context, tx *sql.Tx, actorUserID, worldID string, chunkX, chunkY int32, version uint64, samplesPerSide uint32, chunkWorldSize, sampleSpacing float64) (func(), error)
}

type LayerEventWriter interface {
	PersistTerrainLayerMutation(ctx context.Context, tx *sql.Tx, actorUserID, worldID, layerID, eventType, resourceID string, version uint64, chunkX, chunkY int32) (func(), error)
}

type AtomicChunkStore interface {
	PutChunkWithEvent(ctx context.Context, userID, worldID string, chunkX, chunkY int32, input PutChunkInput, writer ChunkEventWriter) (Chunk, error)
}
