package world

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type LandHandler struct {
	Store LandRegionStore
}

func (h LandHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("GET /api/v1/worlds/{worldID}/land/regions/{regionX}/{regionY}",
		auth.Middleware(http.HandlerFunc(h.getRegion)))
}

func (h LandHandler) getRegion(w http.ResponseWriter, r *http.Request) {
	worldID := r.PathValue("worldID")
	if !uuidPattern.MatchString(worldID) {
		writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID")
		return
	}
	regionX64, errX := strconv.ParseInt(r.PathValue("regionX"), 10, 32)
	regionY64, errY := strconv.ParseInt(r.PathValue("regionY"), 10, 32)
	if errX != nil || errY != nil {
		writeError(w, http.StatusBadRequest, "invalid_region_coordinates", "regionX and regionY must be signed 32-bit integers")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	region, err := h.Store.GetLandRegion(r.Context(), principal.UserID, worldID, int32(regionX64), int32(regionY64))
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "world not found or not visible")
	case errors.Is(err, ErrLandRegionIntegrity):
		writeError(w, http.StatusInternalServerError, "land_region_integrity", "land region allocation is incomplete or inconsistent")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not load land region")
	default:
		writeJSON(w, http.StatusOK, region)
	}
}
