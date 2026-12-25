package terrain

import (
	"errors"
	"net/http"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

func (h Handler) registerTerrainManifestRoute(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("GET /api/v1/worlds/{worldID}/terrain/manifest", auth.Middleware(http.HandlerFunc(h.getTerrainManifest)))
}

func (h Handler) getTerrainManifest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Vary", "Authorization")
	worldID := r.PathValue("worldID")
	if !worldIDPattern.MatchString(worldID) {
		writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID")
		return
	}
	store, ok := h.Store.(TerrainManifestStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "terrain_manifest_unavailable", "terrain manifest storage is not configured")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	manifest, err := store.GetTerrainManifest(r.Context(), principal.UserID, worldID)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "world not found")
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "terrain manifest access denied")
	case errors.Is(err, ErrTerrainManifestTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "terrain_manifest_too_large", "terrain manifest exceeds the supported resource limit; request a smaller Scene")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not create terrain manifest snapshot")
	default:
		writeJSON(w, http.StatusOK, manifest)
	}
}
