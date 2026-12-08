package world

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type LandHandler struct {
	Store LandMutationStore
}

func (h LandHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("GET /api/v1/worlds/{worldID}/land/regions/{regionX}/{regionY}", auth.Middleware(http.HandlerFunc(h.getRegion)))
	mux.Handle("POST /api/v1/worlds/{worldID}/land/regions/{regionX}/{regionY}/parcels", auth.Middleware(http.HandlerFunc(h.createParcel)))
	mux.Handle("PUT /api/v1/worlds/{worldID}/land/regions/{regionX}/{regionY}/allocation", auth.Middleware(http.HandlerFunc(h.allocateCells)))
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

func parseLandRegionPath(r *http.Request) (string, int32, int32, bool) {
	worldID := r.PathValue("worldID")
	if !uuidPattern.MatchString(worldID) { return "", 0, 0, false }
	x, errX := strconv.ParseInt(r.PathValue("regionX"), 10, 32)
	y, errY := strconv.ParseInt(r.PathValue("regionY"), 10, 32)
	if errX != nil || errY != nil { return "", 0, 0, false }
	return worldID, int32(x), int32(y), true
}

func (h LandHandler) createParcel(w http.ResponseWriter, r *http.Request) {
	worldID, regionX, regionY, ok := parseLandRegionPath(r)
	if !ok { writeError(w, http.StatusBadRequest, "invalid_land_region", "worldID must be a UUID and region coordinates must be signed 32-bit integers"); return }
	var in CreateLandParcelInput
	if err := decodeJSON(w, r, &in); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
	principal, _ := identity.FromContext(r.Context())
	result, err := h.Store.CreateLandParcel(r.Context(), principal.UserID, worldID, regionX, regionY, in)
	switch {
	case errors.Is(err, ErrNotFound): writeError(w, http.StatusNotFound, "not_found", "world or land region not found")
	case errors.Is(err, ErrLandForbidden): writeError(w, http.StatusForbidden, "forbidden", "land parcel editing requires world owner, admin or editor permission")
	case errors.Is(err, ErrLandRevisionConflict): writeError(w, http.StatusConflict, "revision_conflict", "land region revision is stale")
	case errors.Is(err, ErrInvalidLandMutation): writeError(w, http.StatusBadRequest, "invalid_land_mutation", err.Error())
	case errors.Is(err, ErrLandRegionIntegrity): writeError(w, http.StatusConflict, "land_region_integrity", "land region cell allocation is inconsistent")
	case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not create land parcel")
	default: writeJSON(w, http.StatusCreated, result)
	}
}

func (h LandHandler) allocateCells(w http.ResponseWriter, r *http.Request) {
	worldID, regionX, regionY, ok := parseLandRegionPath(r)
	if !ok { writeError(w, http.StatusBadRequest, "invalid_land_region", "worldID must be a UUID and region coordinates must be signed 32-bit integers"); return }
	var in AllocateLandCellsInput
	if err := decodeJSON(w, r, &in); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
	principal, _ := identity.FromContext(r.Context())
	result, err := h.Store.AllocateLandCells(r.Context(), principal.UserID, worldID, regionX, regionY, in)
	switch {
	case errors.Is(err, ErrNotFound): writeError(w, http.StatusNotFound, "not_found", "world, region or target parcel not found")
	case errors.Is(err, ErrLandForbidden): writeError(w, http.StatusForbidden, "forbidden", "land allocation requires world owner, admin or editor permission")
	case errors.Is(err, ErrLandRevisionConflict): writeError(w, http.StatusConflict, "revision_conflict", "land region revision is stale")
	case errors.Is(err, ErrInvalidLandMutation): writeError(w, http.StatusBadRequest, "invalid_land_mutation", err.Error())
	case errors.Is(err, ErrLandRegionIntegrity): writeError(w, http.StatusConflict, "land_region_integrity", "land region cell allocation is inconsistent")
	case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not allocate land cells")
	default: writeJSON(w, http.StatusOK, result)
	}
}
