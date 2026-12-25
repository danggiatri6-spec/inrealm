package terrain

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type putWaterConfigInput struct {
	ExpectedVersion uint64  `json:"expected_version"`
	SurfaceElevationM float64 `json:"surface_elevation_m"`
}

func parseLayerPath(r *http.Request) (string, string, bool) {
	worldID := r.PathValue("worldID")
	layerID := r.PathValue("layerID")
	if !worldIDPattern.MatchString(worldID) { return "", "", false }
	if layerID != "" && !worldIDPattern.MatchString(layerID) { return "", "", false }
	return worldID, layerID, true
}

func (h Handler) registerLayerRoutes(mux *http.ServeMux, auth identity.Authenticator) {
	h.registerTerrainManifestRoute(mux, auth)
	mux.Handle("GET /api/v1/worlds/{worldID}/terrain/layers", auth.Middleware(http.HandlerFunc(h.listLayers)))
	mux.Handle("POST /api/v1/worlds/{worldID}/terrain/layers", auth.Middleware(http.HandlerFunc(h.createLayer)))
	mux.Handle("DELETE /api/v1/worlds/{worldID}/terrain/layers/{layerID}", auth.Middleware(http.HandlerFunc(h.deleteLayer)))
	h.registerLayerUpdateRoute(mux, auth)
	mux.Handle("GET /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water", auth.Middleware(http.HandlerFunc(h.getWaterConfig)))
	mux.Handle("PUT /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water", auth.Middleware(http.HandlerFunc(h.putWaterConfig)))
	h.registerLayerChunkRoutes(mux, auth)
	h.registerWaterBodyRoutes(mux, auth)
}

func (h Handler) layerStore(w http.ResponseWriter) (LayerStore, bool) {
	store, ok := h.Store.(LayerStore)
	if !ok { writeError(w, http.StatusNotImplemented, "terrain_layers_unavailable", "layer-aware terrain storage is not configured") }
	return store, ok
}

func (h Handler) listLayers(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Vary", "Authorization")
	store, ok := h.layerStore(w); if !ok { return }
	worldID, _, valid := parseLayerPath(r); if !valid {
		writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID"); return
	}
	principal, _ := identity.FromContext(r.Context())
	items, err := store.ListLayers(r.Context(), principal.UserID, worldID)
	switch {
	case errors.Is(err, ErrNotFound): writeError(w, http.StatusNotFound, "not_found", "world not found")
	case errors.Is(err, ErrForbidden): writeError(w, http.StatusForbidden, "forbidden", "terrain layer access denied")
	case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not list terrain layers")
	default: writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func (h Handler) createLayer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Vary", "Authorization")
	store, ok := h.layerStore(w); if !ok { return }
	worldID, _, valid := parseLayerPath(r); if !valid {
		writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID"); return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body); decoder.DisallowUnknownFields()
	var input CreateLayerInput
	if err := decoder.Decode(&input); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF { writeError(w, http.StatusBadRequest, "invalid_json", "request must contain exactly one JSON value"); return }
	if err := ValidateCreateLayerInput(input); err != nil { writeError(w, http.StatusBadRequest, "invalid_layer", err.Error()); return }
	principal, _ := identity.FromContext(r.Context())
	item, err := store.CreateLayer(r.Context(), principal.UserID, worldID, input)
	switch {
	case errors.Is(err, ErrNotFound): writeError(w, http.StatusNotFound, "not_found", "world not found")
	case errors.Is(err, ErrForbidden): writeError(w, http.StatusForbidden, "forbidden", "terrain layer edit access denied")
	case err != nil:
		if err.Error() == "world has reached the maximum of 32 terrain layers" { writeError(w, http.StatusConflict, "layer_limit_reached", err.Error()) } else { writeError(w, http.StatusInternalServerError, "internal_error", "could not create terrain layer") }
	default: writeJSON(w, http.StatusCreated, item)
	}
}

func (h Handler) getWaterConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Vary", "Authorization")
	store, ok := h.layerStore(w); if !ok { return }
	worldID, layerID, valid := parseLayerPath(r); if !valid {
		writeError(w, http.StatusBadRequest, "invalid_layer_path", "worldID and layerID must be UUIDs"); return
	}
	principal, _ := identity.FromContext(r.Context())
	item, err := store.GetWaterConfig(r.Context(), principal.UserID, worldID, layerID)
	switch {
	case errors.Is(err, ErrNotFound): writeError(w, http.StatusNotFound, "not_found", "water configuration not found")
	case errors.Is(err, ErrForbidden): writeError(w, http.StatusForbidden, "forbidden", "water configuration access denied")
	case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not load water configuration")
	default: writeJSON(w, http.StatusOK, item)
	}
}

func (h Handler) putWaterConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Vary", "Authorization")
	store, ok := h.layerStore(w); if !ok { return }
	worldID, layerID, valid := parseLayerPath(r); if !valid {
		writeError(w, http.StatusBadRequest, "invalid_layer_path", "worldID and layerID must be UUIDs"); return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body); decoder.DisallowUnknownFields()
	var input putWaterConfigInput
	if err := decoder.Decode(&input); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF { writeError(w, http.StatusBadRequest, "invalid_json", "request must contain exactly one JSON value"); return }
	if input.ExpectedVersion > uint64(1)<<63-1 { writeError(w, http.StatusBadRequest, "invalid_water_config", "expected_version must fit a signed 64-bit integer"); return }
	if !finite(input.SurfaceElevationM) { writeError(w, http.StatusBadRequest, "invalid_water_config", "surface_elevation_m must be finite"); return }
	principal, _ := identity.FromContext(r.Context())
	item, err := store.PutWaterConfig(r.Context(), principal.UserID, worldID, layerID, input.ExpectedVersion, input.SurfaceElevationM)
	switch {
	case errors.Is(err, ErrNotFound): writeError(w, http.StatusNotFound, "not_found", "terrain layer not found")
	case errors.Is(err, ErrForbidden): writeError(w, http.StatusForbidden, "forbidden", "water configuration edit access denied")
	case errors.Is(err, ErrVersionConflict): writeError(w, http.StatusConflict, "water_version_conflict", "water configuration changed; reload it before editing")
	case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not save water configuration")
	default: writeJSON(w, http.StatusOK, item)
	}
}
