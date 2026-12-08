package world

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type ScenePackagesHandler struct {
	Worlds Store
	Packages ScenePackageStore
}

type ScenePackageLifecycleStore interface {
	SetScenePackageStatus(ctx context.Context, ownerID, worldID, packageID, status string) error
}

func (h ScenePackagesHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("GET /api/v1/worlds/{worldID}/scenes", auth.Middleware(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/worlds/{worldID}/scenes", auth.Middleware(http.HandlerFunc(h.publish)))
	mux.Handle("PATCH /api/v1/worlds/{worldID}/scenes/{packageID}", auth.Middleware(http.HandlerFunc(h.setStatus)))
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
