package terrain

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

var worldIDPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type ChunkReplicator interface {
	PublishTerrainChunkUpdated(ctx context.Context, actorUserID, worldID string, chunkX, chunkY int32, version uint64, samplesPerSide uint32, chunkWorldSize, sampleSpacing float64) error
}

type Handler struct {
	Store Store
	Replicator ChunkReplicator
}

func (h Handler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("GET /api/v1/worlds/{worldID}/terrain/chunks/{chunkX}/{chunkY}",
		auth.Middleware(http.HandlerFunc(h.getChunk)))
	mux.Handle("PUT /api/v1/worlds/{worldID}/terrain/chunks/{chunkX}/{chunkY}",
		auth.Middleware(http.HandlerFunc(h.putChunk)))
	h.registerLayerRoutes(mux, auth)
}

func parseChunkPath(r *http.Request) (string, int32, int32, bool) {
	worldID := r.PathValue("worldID")
	if !worldIDPattern.MatchString(worldID) {
		return "", 0, 0, false
	}
	x, err := strconv.ParseInt(r.PathValue("chunkX"), 10, 32)
	if err != nil {
		return "", 0, 0, false
	}
	y, err := strconv.ParseInt(r.PathValue("chunkY"), 10, 32)
	if err != nil {
		return "", 0, 0, false
	}
	return worldID, int32(x), int32(y), true
}

func (h Handler) getChunk(w http.ResponseWriter, r *http.Request) {
	// Terrain is tenant-scoped data. Never let a shared proxy cache a response
	// and replay it to a different authenticated tenant.
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Vary", "Authorization")
	worldID, chunkX, chunkY, ok := parseChunkPath(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_chunk_path", "worldID must be a UUID and chunk coordinates must be 32-bit integers")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	chunk, err := h.Store.GetChunk(r.Context(), principal.UserID, worldID, chunkX, chunkY)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "terrain chunk not found")
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "terrain chunk access denied")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not load terrain chunk")
	default:
		writeJSON(w, http.StatusOK, chunk)
	}
}

func (h Handler) putChunk(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Vary", "Authorization")
	worldID, chunkX, chunkY, ok := parseChunkPath(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_chunk_path", "worldID must be a UUID and chunk coordinates must be 32-bit integers")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input PutChunkInput
	if err := decoder.Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid_json", "request must contain exactly one JSON value")
		return
	}
	if err := validateChunkInput(input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_terrain_chunk", err.Error())
		return
	}

	principal, _ := identity.FromContext(r.Context())
	var chunk Chunk
	var err error
	atomicReplication := false
	if store, ok := h.Store.(AtomicChunkStore); ok {
		if writer, writerOK := h.Replicator.(ChunkEventWriter); writerOK {
			chunk, err = store.PutChunkWithEvent(r.Context(), principal.UserID, worldID, chunkX, chunkY, input, writer)
			atomicReplication = true
		} else {
			chunk, err = h.Store.PutChunk(r.Context(), principal.UserID, worldID, chunkX, chunkY, input)
		}
	} else {
		chunk, err = h.Store.PutChunk(r.Context(), principal.UserID, worldID, chunkX, chunkY, input)
	}
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "world not found")
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "user cannot edit terrain in this world")
	case errors.Is(err, ErrVersionConflict):
		writeError(w, http.StatusConflict, "terrain_version_conflict", "terrain chunk has changed; reload it before editing")
	case errors.Is(err, ErrLegacyLayerConflict):
		writeError(w, http.StatusConflict, "terrain_layer_conflict", "the default layer has newer layer-aware edits; reload and reconcile before writing legacy terrain")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not save terrain chunk")
	default:
		if h.Replicator != nil && !atomicReplication {
			if err := h.Replicator.PublishTerrainChunkUpdated(r.Context(), principal.UserID, worldID, chunkX, chunkY, chunk.Version, chunk.SamplesPerSide, chunk.ChunkWorldSize, chunk.SampleSpacing); err != nil {
				// The terrain write is already durable. Do not turn a successful write into
				// an apparent failure that could cause a stale-version retry.
				log.Printf("terrain chunk persisted but realtime notification failed: world=%s chunk=(%d,%d) version=%d: %v", worldID, chunkX, chunkY, chunk.Version, err)
			}
		}
		writeJSON(w, http.StatusOK, chunk)
	}
}

func validateChunkInput(input PutChunkInput) error {
	if input.ExpectedVersion > uint64(1)<<63-1 { return errors.New("expected_version must fit a signed 64-bit integer") }
	if input.SamplesPerSide < 2 || input.SamplesPerSide > 129 {
		return errors.New("samples_per_side must be between 2 and 129")
	}
	if !finitePositive(input.ChunkWorldSize) || !finitePositive(input.SampleSpacing) {
		return errors.New("chunk_world_size and sample_spacing must be finite, positive and below 1000000")
	}
	span := float64(input.SamplesPerSide-1) * input.SampleSpacing
	tolerance := math.Max(1.0, input.ChunkWorldSize) * 1e-6
	if math.Abs(span-input.ChunkWorldSize) > tolerance {
		return errors.New("sample_spacing must span exactly one chunk")
	}
	expected := int(input.SamplesPerSide) * int(input.SamplesPerSide)
	if len(input.Elevations) != expected {
		return errors.New("elevations length must equal samples_per_side squared")
	}
	for _, elevation := range input.Elevations {
		if math.IsNaN(elevation) || math.IsInf(elevation, 0) {
			return errors.New("elevations must contain only finite numbers")
		}
	}
	return nil
}

func finitePositive(value float64) bool {
	return value > 0 && value < 1000000 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}
