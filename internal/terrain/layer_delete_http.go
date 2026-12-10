package terrain

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type deleteLayerInput struct {
	ExpectedVersion uint64 `json:"expected_version"`
}

func (h Handler) deleteLayer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Vary", "Authorization")
	store, ok := h.Store.(LayerDeleteStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "terrain_layer_deletes_unavailable", "terrain layer deletion storage is not configured")
		return
	}
	worldID, layerID, valid := parseLayerPath(r)
	if !valid || layerID == "" {
		writeError(w, http.StatusBadRequest, "invalid_layer_path", "worldID and layerID must be UUIDs")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input deleteLayerInput
	if err := decoder.Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid_json", "request must contain exactly one JSON value")
		return
	}
	if input.ExpectedVersion == 0 || input.ExpectedVersion > uint64(1)<<63-1 {
		writeError(w, http.StatusBadRequest, "invalid_layer", "expected_version must be a positive signed 64-bit integer")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	err := store.DeleteLayer(r.Context(), principal.UserID, worldID, layerID, input.ExpectedVersion)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "terrain layer not found")
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "terrain layer delete access denied")
	case errors.Is(err, ErrDefaultLayerCannotDelete):
		writeError(w, http.StatusConflict, "default_terrain_layer", "the default terrain layer cannot be deleted")
	case errors.Is(err, ErrVersionConflict):
		writeError(w, http.StatusConflict, "terrain_layer_version_conflict", "terrain layer changed; reload it before deleting")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not delete terrain layer")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
