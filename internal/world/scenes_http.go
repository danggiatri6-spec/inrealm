package world

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type ScenePackagesHandler struct {
	Worlds Store
	Packages ScenePackageStore
}

type ScenePackageLifecycleStore interface {
	SetScenePackageStatus(ctx context.Context, ownerID, worldID, packageID, status string) error
}

type WorldPlanScenePackageStore interface {
	SetWorldPlanScenePackages(ctx context.Context, ownerID, worldID, planCode string, packageIDs []string) error
}

func (h ScenePackagesHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("GET /api/v1/worlds/{worldID}/scenes", auth.Middleware(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/worlds/{worldID}/scenes", auth.Middleware(http.HandlerFunc(h.publish)))
	mux.Handle("PATCH /api/v1/worlds/{worldID}/scenes/{packageID}", auth.Middleware(http.HandlerFunc(h.setStatus)))
	mux.Handle("GET /api/v1/worlds/{worldID}/scenes/{packageID}/access", auth.Middleware(http.HandlerFunc(h.access)))
	mux.Handle("POST /api/v1/worlds/{worldID}/scenes/{packageID}/entitlements", auth.Middleware(http.HandlerFunc(h.grantAccess)))
	mux.Handle("DELETE /api/v1/worlds/{worldID}/scenes/{packageID}/entitlements/{userID}", auth.Middleware(http.HandlerFunc(h.revokeAccess)))
	mux.Handle("PUT /api/v1/worlds/{worldID}/plans/{planCode}/scene-packages", auth.Middleware(http.HandlerFunc(h.setPlanPackages)))
}

func (h ScenePackagesHandler) list(w http.ResponseWriter, r *http.Request) {
	worldID := r.PathValue("worldID")
	if !uuidPattern.MatchString(worldID) {
		writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	if _, err := h.Worlds.Get(r.Context(), principal.UserID, worldID); errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "world not found or not visible")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not authorize world access")
		return
	}
	items, err := h.Packages.ListScenePackages(r.Context(), worldID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not list scene packages")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h ScenePackagesHandler) publish(w http.ResponseWriter, r *http.Request) {
	worldID := r.PathValue("worldID")
	if !uuidPattern.MatchString(worldID) {
		writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID")
		return
	}
	var in PublishScenePackageInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	in.PackageID = strings.TrimSpace(in.PackageID)
	in.SceneID = strings.TrimSpace(in.SceneID)
	in.Version = strings.TrimSpace(in.Version)
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.ManifestURL = strings.TrimSpace(in.ManifestURL)
	in.ManifestSHA256 = strings.TrimSpace(in.ManifestSHA256)
	if err := validateScenePackageInput(in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_scene_package", err.Error())
		return
	}
	principal, _ := identity.FromContext(r.Context())
	item, err := h.Packages.PublishScenePackage(r.Context(), principal.UserID, worldID, in)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "world not found")
	case errors.Is(err, ErrScenePackageForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "only the world owner can publish scene packages")
	case errors.Is(err, ErrScenePackageConflict):
		writeError(w, http.StatusConflict, "scene_version_exists", "this scene version already exists")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not publish scene package")
	default:
		writeJSON(w, http.StatusCreated, item)
	}
}

func (h ScenePackagesHandler) setStatus(w http.ResponseWriter, r *http.Request) {
	worldID := r.PathValue("worldID")
	packageID := r.PathValue("packageID")
	if !uuidPattern.MatchString(worldID) {
		writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID")
		return
	}
	if !uuidPattern.MatchString(packageID) {
		writeError(w, http.StatusBadRequest, "invalid_package_id", "packageID must be a UUID")
		return
	}
	var in struct {
		Status string `json:"status"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	in.Status = strings.TrimSpace(in.Status)
	if in.Status != "published" && in.Status != "disabled" {
		writeError(w, http.StatusBadRequest, "invalid_status", "status must be published or disabled")
		return
	}
	store, ok := h.Packages.(ScenePackageLifecycleStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "not_implemented", "scene package lifecycle is unavailable")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	err := store.SetScenePackageStatus(r.Context(), principal.UserID, worldID, packageID, in.Status)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "scene package not found")
	case errors.Is(err, ErrScenePackageForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "only the world owner can change scene package status")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not update scene package status")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h ScenePackagesHandler) access(w http.ResponseWriter, r *http.Request) {
	worldID, packageID := r.PathValue("worldID"), r.PathValue("packageID")
	if !uuidPattern.MatchString(worldID) || !uuidPattern.MatchString(packageID) {
		writeError(w, http.StatusBadRequest, "invalid_id", "worldID and packageID must be UUIDs")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	if _, err := h.Worlds.Get(r.Context(), principal.UserID, worldID); err != nil {
		if errors.Is(err, ErrNotFound) { writeError(w, http.StatusNotFound, "not_found", "world not found or not visible") } else {
			writeError(w, http.StatusInternalServerError, "internal_error", "could not authorize world access")
		}
		return
	}
	store, ok := h.Packages.(ScenePackageEntitlementStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "not_implemented", "scene entitlement checks are unavailable")
		return
	}
	decision, err := store.GetScenePackageAccess(r.Context(), principal.UserID, worldID, packageID)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "published scene package not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not evaluate scene entitlement")
		return
	}
	writeJSON(w, http.StatusOK, decision)
}

func (h ScenePackagesHandler) grantAccess(w http.ResponseWriter, r *http.Request) {
	worldID, packageID := r.PathValue("worldID"), r.PathValue("packageID")
	if !uuidPattern.MatchString(worldID) || !uuidPattern.MatchString(packageID) {
		writeError(w, http.StatusBadRequest, "invalid_id", "worldID and packageID must be UUIDs")
		return
	}
	var in struct {
		UserID string `json:"user_id"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if !uuidPattern.MatchString(in.UserID) {
		writeError(w, http.StatusBadRequest, "invalid_user_id", "user_id must be a UUID")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	store, ok := h.Packages.(ScenePackageEntitlementStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "not_implemented", "scene entitlement management is unavailable")
		return
	}
	item, err := store.GrantScenePackageAccess(r.Context(), principal.UserID, worldID, packageID, in.UserID, in.ExpiresAt)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "world, published scene package or active target user not found")
	case errors.Is(err, ErrSceneEntitlementForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "only the world owner can grant scene access")
	case errors.Is(err, ErrInvalidSceneEntitlement):
		writeError(w, http.StatusBadRequest, "invalid_entitlement", err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not grant scene entitlement")
	default:
		writeJSON(w, http.StatusCreated, item)
	}
}

func (h ScenePackagesHandler) revokeAccess(w http.ResponseWriter, r *http.Request) {
	worldID, packageID, userID := r.PathValue("worldID"), r.PathValue("packageID"), r.PathValue("userID")
	if !uuidPattern.MatchString(worldID) || !uuidPattern.MatchString(packageID) || !uuidPattern.MatchString(userID) {
		writeError(w, http.StatusBadRequest, "invalid_id", "worldID, packageID and userID must be UUIDs")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	store, ok := h.Packages.(ScenePackageEntitlementStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "not_implemented", "scene entitlement management is unavailable")
		return
	}
	err := store.RevokeScenePackageAccess(r.Context(), principal.UserID, worldID, packageID, userID)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "scene package or owner grant not found")
	case errors.Is(err, ErrSceneEntitlementForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "only the world owner can revoke owner-issued scene access")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not revoke scene entitlement")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h ScenePackagesHandler) setPlanPackages(w http.ResponseWriter, r *http.Request) {
	worldID, planCode := r.PathValue("worldID"), strings.TrimSpace(r.PathValue("planCode"))
	if !uuidPattern.MatchString(worldID) {
		writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID")
		return
	}
	var in struct {
		PackageIDs []string `json:"package_ids"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if in.PackageIDs == nil {
		writeError(w, http.StatusBadRequest, "invalid_plan_mapping", "package_ids is required; use an empty array to clear the mapping")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	store, ok := h.Packages.(WorldPlanScenePackageStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "not_implemented", "plan package mapping is unavailable")
		return
	}
	err := store.SetWorldPlanScenePackages(r.Context(), principal.UserID, worldID, planCode, in.PackageIDs)
	switch {
	case errors.Is(err, ErrSceneEntitlementForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "only the world owner can configure subscription plan packages")
	case errors.Is(err, ErrInvalidSceneEntitlement):
		writeError(w, http.StatusBadRequest, "invalid_plan_mapping", err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not update subscription plan packages")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
