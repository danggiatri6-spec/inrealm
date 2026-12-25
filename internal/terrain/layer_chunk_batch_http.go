package terrain

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

func (h Handler) registerLayerChunkBatchRoute(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("GET /api/v1/worlds/{worldID}/terrain/layers/{layerID}/chunks", auth.Middleware(http.HandlerFunc(h.getLayerChunks)))
}

func (h Handler) getLayerChunks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Vary", "Authorization")
	worldID, layerID, valid := parseLayerPath(r)
	if !valid || layerID == "" {
		writeError(w, http.StatusBadRequest, "invalid_layer_path", "worldID and layerID must be UUIDs")
		return
	}
	parseBound := func(key string) (int32, bool) {
		raw := r.URL.Query().Get(key)
		if raw == "" {
			return 0, false
		}
		value, err := strconv.ParseInt(raw, 10, 32)
		return int32(value), err == nil
	}
	minX, okMinX := parseBound("min_x")
	maxX, okMaxX := parseBound("max_x")
	minY, okMinY := parseBound("min_y")
	maxY, okMaxY := parseBound("max_y")
	if !okMinX || !okMaxX || !okMinY || !okMaxY {
		writeError(w, http.StatusBadRequest, "invalid_chunk_bounds", "min_x, max_x, min_y and max_y must be 32-bit integer query parameters")
		return
	}
	if err := ValidateLayerChunkBatchBounds(minX, maxX, minY, maxY); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_chunk_bounds", err.Error())
		return
	}
	store, ok := h.Store.(LayerChunkBatchStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "terrain_chunk_batch_unavailable", "batch terrain chunk storage is not configured")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	items, err := store.GetLayerChunks(r.Context(), principal.UserID, worldID, layerID, minX, maxX, minY, maxY)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "terrain layer not found")
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "terrain layer chunk access denied")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not load terrain chunk batch")
	default:
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}
