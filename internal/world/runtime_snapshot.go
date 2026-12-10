package world

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

const (
	runtimeSnapshotFormatVersion = 2
	runtimeSnapshotMaxBytes      = 8 << 20
)

var (
	ErrRuntimeSnapshotForbidden = errors.New("runtime snapshot operation forbidden")
	ErrRuntimeSnapshotTooLarge  = errors.New("runtime snapshot exceeds the supported size")
	ErrRuntimeSnapshotNotFound  = errors.New("runtime snapshot not found")
)

type RuntimeSnapshotTerrainChunk struct {
	ChunkX         int32           `json:"chunk_x"`
	ChunkY         int32           `json:"chunk_y"`
	SamplesPerSide int16           `json:"samples_per_side"`
	ChunkWorldSize float64         `json:"chunk_world_size"`
	SampleSpacing  float64         `json:"sample_spacing"`
	Elevations     json.RawMessage `json:"elevations"`
	Version        int64           `json:"version"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

type RuntimeSnapshotTerrainLayerChunk struct {
	ChunkX int32 `json:"chunk_x"`
	ChunkY int32 `json:"chunk_y"`
	SamplesPerSide int16 `json:"samples_per_side"`
	ChunkWorldSize float64 `json:"chunk_world_size"`
	SampleSpacing float64 `json:"sample_spacing"`
	HeightOffsets json.RawMessage `json:"height_offsets"`
	Version int64 `json:"version"`
	UpdatedAt time.Time `json:"updated_at"`
}

type RuntimeSnapshotWaterConfig struct {
	SurfaceElevationM float64 `json:"surface_elevation_m"`
	WaterConfigVersion int64 `json:"water_config_version"`
}

type RuntimeSnapshotWaterBody struct {
	ID string `json:"id"`
	Type string `json:"water_type"`
	Name string `json:"name"`
	Geometry json.RawMessage `json:"geometry"`
	Version int64 `json:"version"`
	UpdatedAt time.Time `json:"updated_at"`
}

type RuntimeSnapshotTerrainLayer struct {
	ID string `json:"id"`
	Name string `json:"name"`
	ReferenceElevationM float64 `json:"reference_elevation_m"`
	MinHeightOffsetM float64 `json:"min_height_offset_m"`
	MaxHeightOffsetM float64 `json:"max_height_offset_m"`
	Version int64 `json:"version"`
	WaterConfig RuntimeSnapshotWaterConfig `json:"water_config"`
	Chunks []RuntimeSnapshotTerrainLayerChunk `json:"chunks"`
	WaterBodies []RuntimeSnapshotWaterBody `json:"water_bodies"`
}

type RuntimeSnapshotPayload struct {
	FormatVersion int `json:"format_version"`
	WorldID string `json:"world_id"`
	WorldInstanceID string `json:"world_instance_id"`
	ThroughSequence int64 `json:"through_sequence"`
	CapturedAt time.Time `json:"captured_at"`
	Entities []Entity `json:"entities"`
	RoomAudio *RoomAudioState `json:"room_audio,omitempty"`
	TerrainChunks []RuntimeSnapshotTerrainChunk `json:"terrain_chunks"`
	TerrainLayers []RuntimeSnapshotTerrainLayer `json:"terrain_layers"`
}

type RuntimeSnapshot struct {
	ID                   string          `json:"id"`
	WorldInstanceID      string          `json:"world_instance_id"`
	ThroughSequence      int64           `json:"through_sequence"`
	SnapshotFormatVersion int            `json:"snapshot_format_version"`
	SnapshotPayload      json.RawMessage `json:"snapshot_payload"`
	PayloadSHA256        string          `json:"payload_sha256"`
	PayloadSHA256Wire     string          `json:"payload_sha256_wire,omitempty"`
	CreatedAt            time.Time       `json:"created_at"`
}

type RuntimeSnapshotStore interface {
	CreateRuntimeSnapshot(context.Context, string, string) (RuntimeSnapshot, error)
	GetLatestRuntimeSnapshot(context.Context, string, string) (RuntimeSnapshot, error)
}

func (s SQLStore) CreateRuntimeSnapshot(ctx context.Context, userID, instanceID string) (RuntimeSnapshot, error) {
	var sessionID string
	err := s.DB.QueryRowContext(ctx, `SELECT id::text FROM world_sessions
		WHERE instance_id=$1 AND user_id=$2 AND status='active' AND lease_expires_at>now()
		ORDER BY last_seen_at DESC LIMIT 1`, instanceID, userID).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) { return RuntimeSnapshot{}, ErrRuntimeSnapshotForbidden }
	if err != nil { return RuntimeSnapshot{}, fmt.Errorf("find active snapshot session: %w", err) }
	if err := s.checkRuntimeSessionAccess(ctx, sessionID, userID); err != nil {
		return RuntimeSnapshot{}, ErrRuntimeSnapshotForbidden
	}
	snapshot, _, err := s.createRuntimeSnapshot(ctx, userID, instanceID, false, 0)
	return snapshot, err
}

// CreateScheduledRuntimeSnapshot is reserved for the elected background
// scheduler. It rechecks the event threshold while holding the instance row
// lock so concurrent manual/scheduled snapshots cannot create redundant work.
func (s SQLStore) CreateScheduledRuntimeSnapshot(ctx context.Context, instanceID string, minimumEvents int64) (RuntimeSnapshot, bool, error) {
	if minimumEvents < 1 {
		return RuntimeSnapshot{}, false, errors.New("minimum snapshot event count must be positive")
	}
	return s.createRuntimeSnapshot(ctx, "", instanceID, true, minimumEvents)
}

func (s SQLStore) createRuntimeSnapshot(ctx context.Context, userID, instanceID string, system bool, minimumEvents int64) (RuntimeSnapshot, bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("begin runtime snapshot: %w", err) }
	defer tx.Rollback()

	var worldID string
	var through int64
	err = tx.QueryRowContext(ctx, `
		SELECT i.world_id::text, i.last_event_sequence
		FROM world_instances i
		WHERE i.id=$1 AND i.status='running'
		  AND ($2::boolean OR EXISTS (
			SELECT 1 FROM world_sessions ws
			JOIN worlds w ON w.id=i.world_id
			WHERE ws.instance_id=i.id AND ws.user_id=NULLIF($3,'')::uuid
			  AND ws.status='active' AND ws.lease_expires_at>now()
			  AND (w.owner_user_id=NULLIF($3,'')::uuid OR EXISTS (
				SELECT 1 FROM world_memberships m
				WHERE m.world_id=i.world_id AND m.user_id=NULLIF($3,'')::uuid
				  AND m.membership_role IN ('owner','admin')
			  ))
		  ))
		FOR UPDATE OF i
	`, instanceID, system, userID).Scan(&worldID, &through)
	if errors.Is(err, sql.ErrNoRows) { return RuntimeSnapshot{}, false, ErrRuntimeSnapshotForbidden }
	if err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("authorize and lock runtime snapshot instance: %w", err) }
	if system {
		var latest sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(through_sequence) FROM world_instance_snapshots WHERE instance_id=$1`, instanceID).Scan(&latest); err != nil {
			return RuntimeSnapshot{}, false, fmt.Errorf("read latest scheduled snapshot sequence: %w", err)
		}
		lastSnapshotSequence := int64(0)
		if latest.Valid { lastSnapshotSequence = latest.Int64 }
		if through-lastSnapshotSequence < minimumEvents {
			return RuntimeSnapshot{}, false, nil
		}
	}

	payload := RuntimeSnapshotPayload{
		FormatVersion: runtimeSnapshotFormatVersion,
		WorldID: worldID,
		WorldInstanceID: instanceID,
		ThroughSequence: through,
		CapturedAt: time.Now().UTC(),
		Entities: make([]Entity, 0),
		TerrainChunks: make([]RuntimeSnapshotTerrainChunk, 0),
		TerrainLayers: make([]RuntimeSnapshotTerrainLayer, 0),
	}

	entityRows, err := tx.QueryContext(ctx, `SELECT `+entityReturning+`
		FROM world_entities WHERE instance_id=$1 AND deleted_at IS NULL ORDER BY created_at,id`, instanceID)
	if err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("query snapshot entities: %w", err) }
	entityBytes := 0
	for entityRows.Next() {
		entity, scanErr := scanEntity(entityRows)
		if scanErr != nil { entityRows.Close(); return RuntimeSnapshot{}, false, fmt.Errorf("scan snapshot entity: %w", scanErr) }
		entityJSON, marshalErr := json.Marshal(entity)
		if marshalErr != nil { entityRows.Close(); return RuntimeSnapshot{}, false, fmt.Errorf("size snapshot entity: %w", marshalErr) }
		entityBytes += len(entityJSON)
		if entityBytes > runtimeSnapshotMaxBytes {
			entityRows.Close()
			return RuntimeSnapshot{}, false, ErrRuntimeSnapshotTooLarge
		}
		payload.Entities = append(payload.Entities, entity)
	}
	if err := entityRows.Err(); err != nil { entityRows.Close(); return RuntimeSnapshot{}, false, fmt.Errorf("iterate snapshot entities: %w", err) }
	if err := entityRows.Close(); err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("close snapshot entity rows: %w", err) }

	audio, err := scanRoomAudio(tx.QueryRowContext(ctx, `SELECT `+roomAudioColumns+`
		FROM world_instance_audio_state WHERE instance_id=$1`, instanceID))
	if err == nil {
		payload.RoomAudio = &audio
	} else if !errors.Is(err, sql.ErrNoRows) {
		return RuntimeSnapshot{}, false, fmt.Errorf("read snapshot room audio: %w", err)
	}

	terrainRows, err := tx.QueryContext(ctx, `
		SELECT chunk_x, chunk_y, samples_per_side, chunk_world_size,
		       sample_spacing, elevations::text, version, updated_at
		FROM world_terrain_chunks WHERE world_id=$1 ORDER BY chunk_y,chunk_x
	`, worldID)
	if err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("query snapshot terrain: %w", err) }
	terrainBytes := 0
	for terrainRows.Next() {
		var chunk RuntimeSnapshotTerrainChunk
		var elevations string
		if err := terrainRows.Scan(&chunk.ChunkX, &chunk.ChunkY, &chunk.SamplesPerSide,
			&chunk.ChunkWorldSize, &chunk.SampleSpacing, &elevations, &chunk.Version, &chunk.UpdatedAt); err != nil {
			terrainRows.Close()
			return RuntimeSnapshot{}, false, fmt.Errorf("scan snapshot terrain chunk: %w", err)
		}
		chunk.Elevations = json.RawMessage(elevations)
		terrainBytes += len(chunk.Elevations) + 128
		if terrainBytes > runtimeSnapshotMaxBytes {
			terrainRows.Close()
			return RuntimeSnapshot{}, false, ErrRuntimeSnapshotTooLarge
		}
		payload.TerrainChunks = append(payload.TerrainChunks, chunk)
	}
	if err := terrainRows.Err(); err != nil { terrainRows.Close(); return RuntimeSnapshot{}, false, fmt.Errorf("iterate snapshot terrain: %w", err) }
	if err := terrainRows.Close(); err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("close snapshot terrain rows: %w", err) }

	// Include the authoritative multi-layer terrain and water model in the same
	// transaction as legacy terrain so bootstrap and recovery are complete.
	layerRows, err := tx.QueryContext(ctx, `
		SELECT l.id::text, l.name, l.reference_elevation_m,
		       l.min_height_offset_m, l.max_height_offset_m, l.version,
		       wc.surface_elevation_m, wc.water_config_version
		FROM world_terrain_layers l
		LEFT JOIN world_terrain_layer_water wc ON wc.world_id=l.world_id AND wc.layer_id=l.id
		WHERE l.world_id=$1 ORDER BY l.created_at, l.id
	`, worldID)
	if err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("query snapshot terrain layers: %w", err) }
	for layerRows.Next() {
		var layer RuntimeSnapshotTerrainLayer
		var waterSurface sql.NullFloat64
		var waterVersion sql.NullInt64
		if err := layerRows.Scan(&layer.ID, &layer.Name, &layer.ReferenceElevationM,
			&layer.MinHeightOffsetM, &layer.MaxHeightOffsetM, &layer.Version,
			&waterSurface, &waterVersion); err != nil {
			layerRows.Close()
			return RuntimeSnapshot{}, false, fmt.Errorf("scan snapshot terrain layer: %w", err)
		}
		if !waterSurface.Valid || !waterVersion.Valid || waterVersion.Int64 < 1 {
			layerRows.Close()
			return RuntimeSnapshot{}, false, fmt.Errorf("terrain layer %s is missing a valid water configuration", layer.ID)
		}
		layer.WaterConfig.SurfaceElevationM = waterSurface.Float64
		layer.WaterConfig.WaterConfigVersion = waterVersion.Int64
		layer.Chunks = make([]RuntimeSnapshotTerrainLayerChunk, 0)
		layer.WaterBodies = make([]RuntimeSnapshotWaterBody, 0)
		payload.TerrainLayers = append(payload.TerrainLayers, layer)
	}
	if err := layerRows.Err(); err != nil { layerRows.Close(); return RuntimeSnapshot{}, false, fmt.Errorf("iterate snapshot terrain layers: %w", err) }
	if err := layerRows.Close(); err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("close snapshot terrain layer rows: %w", err) }

	for i := range payload.TerrainLayers {
		layer := &payload.TerrainLayers[i]
		chunkRows, err := tx.QueryContext(ctx, `
			SELECT chunk_x, chunk_y, samples_per_side, chunk_world_size,
			       sample_spacing, height_offsets::text, version, updated_at
			FROM world_terrain_layer_chunks WHERE world_id=$1 AND layer_id=$2
			ORDER BY chunk_y, chunk_x
		`, worldID, layer.ID)
		if err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("query snapshot layer chunks: %w", err) }
		for chunkRows.Next() {
			var chunk RuntimeSnapshotTerrainLayerChunk
			var offsets string
			if err := chunkRows.Scan(&chunk.ChunkX, &chunk.ChunkY, &chunk.SamplesPerSide,
				&chunk.ChunkWorldSize, &chunk.SampleSpacing, &offsets, &chunk.Version, &chunk.UpdatedAt); err != nil {
				chunkRows.Close()
				return RuntimeSnapshot{}, false, fmt.Errorf("scan snapshot layer chunk: %w", err)
			}
			chunk.HeightOffsets = json.RawMessage(offsets)
			terrainBytes += len(chunk.HeightOffsets) + 160
			if terrainBytes > runtimeSnapshotMaxBytes { chunkRows.Close(); return RuntimeSnapshot{}, false, ErrRuntimeSnapshotTooLarge }
			layer.Chunks = append(layer.Chunks, chunk)
		}
		if err := chunkRows.Err(); err != nil { chunkRows.Close(); return RuntimeSnapshot{}, false, fmt.Errorf("iterate snapshot layer chunks: %w", err) }
		if err := chunkRows.Close(); err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("close snapshot layer chunk rows: %w", err) }

		bodyRows, err := tx.QueryContext(ctx, `
			SELECT id::text, water_type, name, geometry::text, version, updated_at
			FROM world_water_bodies WHERE world_id=$1 AND layer_id=$2
			ORDER BY water_type, name, id
		`, worldID, layer.ID)
		if err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("query snapshot water bodies: %w", err) }
		for bodyRows.Next() {
			var body RuntimeSnapshotWaterBody
			var geometry string
			if err := bodyRows.Scan(&body.ID, &body.Type, &body.Name, &geometry, &body.Version, &body.UpdatedAt); err != nil {
				bodyRows.Close()
				return RuntimeSnapshot{}, false, fmt.Errorf("scan snapshot water body: %w", err)
			}
			body.Geometry = json.RawMessage(geometry)
			terrainBytes += len(body.Geometry) + 160
			if terrainBytes > runtimeSnapshotMaxBytes { bodyRows.Close(); return RuntimeSnapshot{}, false, ErrRuntimeSnapshotTooLarge }
			layer.WaterBodies = append(layer.WaterBodies, body)
		}
		if err := bodyRows.Err(); err != nil { bodyRows.Close(); return RuntimeSnapshot{}, false, fmt.Errorf("iterate snapshot water bodies: %w", err) }
		if err := bodyRows.Close(); err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("close snapshot water body rows: %w", err) }
	}

	encoded, err := json.Marshal(payload)
	if err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("encode runtime snapshot: %w", err) }
	if len(encoded) > runtimeSnapshotMaxBytes { return RuntimeSnapshot{}, false, ErrRuntimeSnapshotTooLarge }
	// Hash PostgreSQL's canonical jsonb text representation, not the original
	// encoder bytes: jsonb normalizes whitespace and object-key ordering.
	var canonicalPayload []byte
	if err := tx.QueryRowContext(ctx, `SELECT $1::jsonb::text`, encoded).Scan(&canonicalPayload); err != nil {
		return RuntimeSnapshot{}, false, fmt.Errorf("canonicalize runtime snapshot payload: %w", err)
	}
	sum := sha256.Sum256(canonicalPayload)
	checksum := hex.EncodeToString(sum[:])

	var snapshot RuntimeSnapshot
	var canonicalStoredPayload string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_instance_snapshots
			(instance_id,through_sequence,snapshot_format_version,snapshot_payload,payload_sha256)
		VALUES($1,$2,$3,$4::jsonb,$5)
		ON CONFLICT(instance_id,through_sequence) DO UPDATE
		SET snapshot_payload=EXCLUDED.snapshot_payload,
		    payload_sha256=EXCLUDED.payload_sha256
		RETURNING id::text,instance_id::text,through_sequence,snapshot_format_version,
		          snapshot_payload::text,payload_sha256,created_at
	`, instanceID, through, runtimeSnapshotFormatVersion, encoded, checksum).Scan(
		&snapshot.ID, &snapshot.WorldInstanceID, &snapshot.ThroughSequence,
		&snapshot.SnapshotFormatVersion, &canonicalStoredPayload, &snapshot.PayloadSHA256, &snapshot.CreatedAt)
	if err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("persist runtime snapshot: %w", err) }
	// Keep the newest three checkpoints per instance. Recovery always selects
	// the latest usable snapshot; older copies add storage cost without helping
	// once a newer complete snapshot exists.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM world_instance_snapshots
		WHERE instance_id=$1 AND id NOT IN (
			SELECT id FROM world_instance_snapshots
			WHERE instance_id=$1
			ORDER BY through_sequence DESC
			LIMIT 3
		)
	`, instanceID); err != nil {
		return RuntimeSnapshot{}, false, fmt.Errorf("prune superseded runtime snapshots: %w", err)
	}
	snapshot.SnapshotPayload = json.RawMessage(canonicalStoredPayload)
	if err := tx.Commit(); err != nil { return RuntimeSnapshot{}, false, fmt.Errorf("commit runtime snapshot: %w", err) }
	return snapshot, true, nil
}

func (s SQLStore) GetLatestRuntimeSnapshot(ctx context.Context, sessionID, userID string) (RuntimeSnapshot, error) {
	if err := s.checkRuntimeSessionAccess(ctx, sessionID, userID); err != nil {
		return RuntimeSnapshot{}, ErrRuntimeSnapshotForbidden
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT snap.id::text,snap.instance_id::text,snap.through_sequence,
		       snap.snapshot_format_version,snap.snapshot_payload::text,snap.payload_sha256,snap.created_at
		FROM world_instance_snapshots snap
		JOIN world_sessions ws ON ws.instance_id=snap.instance_id
		JOIN world_instances i ON i.id=snap.instance_id
		WHERE ws.id=$1 AND ws.user_id=$2 AND ws.status='active'
		  AND ws.lease_expires_at>now() AND ws.runtime_epoch=i.runtime_epoch AND i.status='running'
		ORDER BY snap.through_sequence DESC
	`, sessionID, userID)
	if err != nil { return RuntimeSnapshot{}, fmt.Errorf("query runtime snapshots: %w", err) }
	defer rows.Close()
	found := false
	for rows.Next() {
		found = true
		var snapshot RuntimeSnapshot
		var canonicalStoredPayload string
		if err := rows.Scan(&snapshot.ID, &snapshot.WorldInstanceID, &snapshot.ThroughSequence,
			&snapshot.SnapshotFormatVersion, &canonicalStoredPayload, &snapshot.PayloadSHA256, &snapshot.CreatedAt); err != nil {
			return RuntimeSnapshot{}, fmt.Errorf("scan runtime snapshot: %w", err)
		}
		snapshot.SnapshotPayload = json.RawMessage(canonicalStoredPayload)
		sum := sha256.Sum256(snapshot.SnapshotPayload)
		if hex.EncodeToString(sum[:]) != snapshot.PayloadSHA256 ||
			!runtimeSnapshotIntegrity(snapshot.SnapshotPayload, snapshot.SnapshotFormatVersion, snapshot.WorldInstanceID, snapshot.ThroughSequence) {
			continue
		}
		// encoding/json compacts RawMessage when embedding it in the HTTP response.
		// Publish a second digest over those exact wire bytes so clients can verify
		// without reimplementing PostgreSQL jsonb canonicalization.
		wirePayload, err := json.Marshal(snapshot.SnapshotPayload)
		if err != nil { return RuntimeSnapshot{}, fmt.Errorf("encode runtime snapshot wire payload: %w", err) }
		var compactPayload json.RawMessage
		if err := json.Unmarshal(wirePayload, &compactPayload); err != nil {
			return RuntimeSnapshot{}, fmt.Errorf("decode compact runtime snapshot wire payload: %w", err)
		}
		wireSum := sha256.Sum256(compactPayload)
		snapshot.PayloadSHA256Wire = hex.EncodeToString(wireSum[:])
		if err := rows.Err(); err != nil { return RuntimeSnapshot{}, fmt.Errorf("iterate runtime snapshots: %w", err) }
		return snapshot, nil
	}
	if err := rows.Err(); err != nil { return RuntimeSnapshot{}, fmt.Errorf("iterate runtime snapshots: %w", err) }
	if !found { return RuntimeSnapshot{}, ErrRuntimeSnapshotNotFound }
	return RuntimeSnapshot{}, errors.New("no checksum-valid runtime snapshot is available")
}

func (h RuntimeHandler) registerRuntimeSnapshots(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/instances/{instanceID}/snapshots", auth.Middleware(http.HandlerFunc(h.createRuntimeSnapshot)))
	mux.Handle("GET /api/v1/world-sessions/{sessionID}/snapshot", auth.Middleware(http.HandlerFunc(h.getRuntimeSnapshot)))
}

func (h RuntimeHandler) runtimeSnapshotStore() (RuntimeSnapshotStore, bool) {
	store, ok := h.Store.(RuntimeSnapshotStore)
	return store, ok
}

func (h RuntimeHandler) createRuntimeSnapshot(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instanceID")
	if !uuidPattern.MatchString(instanceID) { writeError(w, http.StatusBadRequest, "invalid_instance_id", "instanceID must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	store, ok := h.runtimeSnapshotStore()
	if !ok { writeError(w, http.StatusServiceUnavailable, "runtime_snapshot_unavailable", "runtime snapshots are unavailable"); return }
	snapshot, err := store.CreateRuntimeSnapshot(r.Context(), principal.UserID, instanceID)
	switch {
	case errors.Is(err, ErrRuntimeSnapshotForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "active owner or admin session required")
	case errors.Is(err, ErrRuntimeSnapshotTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "snapshot_too_large", "runtime state exceeds the 8 MiB snapshot limit")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "snapshot_create_failed", "could not create runtime snapshot")
	default:
		writeJSON(w, http.StatusCreated, snapshot)
	}
}

func (h RuntimeHandler) getRuntimeSnapshot(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionID")
	if !uuidPattern.MatchString(sessionID) { writeError(w, http.StatusBadRequest, "invalid_session_id", "sessionID must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	store, ok := h.runtimeSnapshotStore()
	if !ok { writeError(w, http.StatusServiceUnavailable, "runtime_snapshot_unavailable", "runtime snapshots are unavailable"); return }
	snapshot, err := store.GetLatestRuntimeSnapshot(r.Context(), sessionID, principal.UserID)
	switch {
	case errors.Is(err, ErrRuntimeSnapshotNotFound):
		writeError(w, http.StatusNotFound, "snapshot_not_found", "no runtime snapshot is available")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "snapshot_read_failed", "could not read or verify runtime snapshot")
	default:
		writeJSON(w, http.StatusOK, snapshot)
	}
}
