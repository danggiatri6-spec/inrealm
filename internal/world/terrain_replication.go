package world

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

)

// TerrainReplication persists a bounded chunk-invalidation event for every
// running instance of a world, then publishes it to that instance's sockets.
// The chunk height samples remain available from the authenticated terrain GET API.
type TerrainReplication struct {
	DB  *sql.DB
	Hub *PresenceHub
}

type terrainChunkUpdatedPayload struct {
	WorldID        string  `json:"world_id"`
	ChunkX         int32   `json:"chunk_x"`
	ChunkY         int32   `json:"chunk_y"`
	TerrainVersion uint64  `json:"terrain_version"`
	SamplesPerSide uint32  `json:"samples_per_side"`
	ChunkWorldSize float64 `json:"chunk_world_size"`
	SampleSpacing  float64 `json:"sample_spacing"`
	FetchRequired  bool    `json:"fetch_required"`
}

func (r TerrainReplication) PublishTerrainChunkUpdated(
	ctx context.Context,
	actorUserID, worldID string,
	chunkX, chunkY int32,
	version uint64,
	samplesPerSide uint32,
	chunkWorldSize, sampleSpacing float64,
) error {
	if r.DB == nil {
		return fmt.Errorf("terrain replication database is not configured")
	}

	rows, err := r.DB.QueryContext(ctx,
		`SELECT id::text FROM world_instances WHERE world_id = $1 AND status = 'running' ORDER BY id`,
		worldID,
	)
	if err != nil {
		return fmt.Errorf("list running world instances for terrain update: %w", err)
	}
	var instanceIDs []string
	for rows.Next() {
		var instanceID string
		if err := rows.Scan(&instanceID); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan running world instance: %w", err)
		}
		instanceIDs = append(instanceIDs, instanceID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate running world instances: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close running world instances: %w", err)
	}

	payload, err := json.Marshal(terrainChunkUpdatedPayload{
		WorldID: worldID, ChunkX: chunkX, ChunkY: chunkY,
		TerrainVersion: version, SamplesPerSide: samplesPerSide,
		ChunkWorldSize: chunkWorldSize, SampleSpacing: sampleSpacing,
		FetchRequired: true,
	})
	if err != nil {
		return fmt.Errorf("encode terrain update event: %w", err)
	}

	for _, instanceID := range instanceIDs {
		tx, err := r.DB.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin terrain event transaction for instance %s: %w", instanceID, err)
		}

		sequence, err := nextEntitySequence(ctx, tx, instanceID)
		if err != nil {
			_ = tx.Rollback()
			// An instance can become sleeping after the initial query. It no
			// longer has connected clients and does not need a live notification.
			if err == ErrRuntimeAccess {
				continue
			}
			return fmt.Errorf("allocate terrain event sequence for instance %s: %w", instanceID, err)
		}

		_, err = tx.ExecContext(ctx, `INSERT INTO world_instance_events
			(instance_id, sequence, event_type, actor_user_id, payload)
			VALUES($1, $2, 'terrain.chunk.updated', $3, $4::jsonb)`,
			instanceID, sequence, actorUserID, string(payload))
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("persist terrain event for instance %s: %w", instanceID, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit terrain event for instance %s: %w", instanceID, err)
		}

		if r.Hub != nil {
			r.Hub.publish(PresenceEvent{
				ProtocolVersion: runtimeProtocolVersion,
				Type: "terrain.chunk.updated",
				WorldInstanceID: instanceID,
				Sequence: sequence,
				Revision: int64(version),
				Payload: json.RawMessage(payload),
				At: time.Now().UTC(),
			})
		}
	}
	return nil
}


// PersistTerrainChunkUpdated writes all per-instance invalidation events using
// the caller's terrain transaction. The returned callback is invoked only after
// that transaction commits, so sockets never observe an event for a rolled-back
// terrain mutation.
func (r TerrainReplication) PersistTerrainChunkUpdated(
	ctx context.Context,
	tx *sql.Tx,
	actorUserID, worldID string,
	chunkX, chunkY int32,
	version uint64,
	samplesPerSide uint32,
	chunkWorldSize, sampleSpacing float64,
) (func(), error) {
	if tx == nil {
		return nil, fmt.Errorf("terrain event transaction is required")
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT id::text FROM world_instances WHERE world_id = $1 AND status = 'running' ORDER BY id`,
		worldID,
	)
	if err != nil {
		return nil, fmt.Errorf("list running world instances for terrain update: %w", err)
	}
	instanceIDs := make([]string, 0)
	for rows.Next() {
		var instanceID string
		if err := rows.Scan(&instanceID); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan running world instance: %w", err)
		}
		instanceIDs = append(instanceIDs, instanceID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate running world instances: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close running world instances: %w", err)
	}

	payload, err := json.Marshal(terrainChunkUpdatedPayload{
		WorldID: worldID,
		ChunkX: chunkX,
		ChunkY: chunkY,
		TerrainVersion: version,
		SamplesPerSide: samplesPerSide,
		ChunkWorldSize: chunkWorldSize,
		SampleSpacing: sampleSpacing,
		FetchRequired: true,
	})
	if err != nil {
		return nil, fmt.Errorf("encode terrain update event: %w", err)
	}

	type pendingEvent struct {
		instanceID string
		sequence int64
	}
	pending := make([]pendingEvent, 0, len(instanceIDs))
	for _, instanceID := range instanceIDs {
		sequence, err := nextEntitySequence(ctx, tx, instanceID)
		if err != nil {
			if err == ErrRuntimeAccess {
				continue
			}
			return nil, fmt.Errorf("allocate terrain event sequence for instance %s: %w", instanceID, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO world_instance_events
			(instance_id, sequence, event_type, actor_user_id, payload)
			VALUES($1, $2, 'terrain.chunk.updated', $3, $4::jsonb)`,
			instanceID, sequence, actorUserID, string(payload)); err != nil {
			return nil, fmt.Errorf("persist terrain event for instance %s: %w", instanceID, err)
		}
		pending = append(pending, pendingEvent{instanceID: instanceID, sequence: sequence})
	}
	return func() {
		if r.Hub == nil {
			return
		}
		for _, event := range pending {
			r.Hub.publish(PresenceEvent{
				ProtocolVersion: runtimeProtocolVersion,
				Type: "terrain.chunk.updated",
				WorldInstanceID: event.instanceID,
				Sequence: event.sequence,
				Revision: int64(version),
				Payload: json.RawMessage(payload),
				At: time.Now().UTC(),
			})
		}
	}, nil
}


// PersistTerrainLayerMutation stores a compact invalidation event in the same
// transaction as a layer/chunk/water mutation. Clients fetch the versioned
// resource from the authenticated Terrain API rather than receiving large data
// blobs over the runtime event stream.
func (r TerrainReplication) PersistTerrainLayerMutation(
	ctx context.Context,
	tx *sql.Tx,
	actorUserID, worldID, layerID, eventType, resourceID string,
	version uint64,
	chunkX, chunkY int32,
) (func(), error) {
	if tx == nil {
		return nil, fmt.Errorf("terrain layer event transaction is required")
	}
	switch eventType {
	case "terrain.layer.created", "terrain.layer.updated",
		"terrain.layer.chunk.updated", "terrain.layer.water.updated",
		"terrain.layer.water_body.created", "terrain.layer.water_body.updated",
		"terrain.layer.water_body.deleted", "terrain.layer.deleted":
	default:
		return nil, fmt.Errorf("unsupported terrain layer event type %q", eventType)
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT id::text FROM world_instances
		 WHERE world_id=$1 AND status='running' ORDER BY id`,
		worldID)
	if err != nil {
		return nil, fmt.Errorf("list running instances for terrain layer event: %w", err)
	}
	instanceIDs := make([]string, 0)
	for rows.Next() {
		var instanceID string
		if err := rows.Scan(&instanceID); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan running instance for terrain layer event: %w", err)
		}
		instanceIDs = append(instanceIDs, instanceID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate running instances for terrain layer event: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close running instances for terrain layer event: %w", err)
	}

	payload, err := json.Marshal(map[string]any{
		"world_id": worldID,
		"layer_id": layerID,
		"resource_id": resourceID,
		"resource_version": version,
		"chunk_x": chunkX,
		"chunk_y": chunkY,
		"fetch_required": true,
	})
	if err != nil {
		return nil, fmt.Errorf("encode terrain layer invalidation payload: %w", err)
	}

	type pendingEvent struct {
		instanceID string
		sequence int64
	}
	pending := make([]pendingEvent, 0, len(instanceIDs))
	for _, instanceID := range instanceIDs {
		sequence, err := nextEntitySequence(ctx, tx, instanceID)
		if err != nil {
			if err == ErrRuntimeAccess {
				continue
			}
			return nil, fmt.Errorf("allocate terrain layer event sequence for %s: %w", instanceID, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO world_instance_events
			(instance_id, sequence, event_type, actor_user_id, payload)
			VALUES($1,$2,$3,$4,$5::jsonb)`,
			instanceID, sequence, eventType, actorUserID, string(payload)); err != nil {
			return nil, fmt.Errorf("persist terrain layer event for %s: %w", instanceID, err)
		}
		pending = append(pending, pendingEvent{instanceID: instanceID, sequence: sequence})
	}

	return func() {
		if r.Hub == nil {
			return
		}
		for _, event := range pending {
			r.Hub.publish(PresenceEvent{
				ProtocolVersion: runtimeProtocolVersion,
				Type: eventType,
				WorldInstanceID: event.instanceID,
				Sequence: event.sequence,
				Revision: int64(version),
				Payload: json.RawMessage(payload),
				At: time.Now().UTC(),
			})
		}
	}, nil
}
