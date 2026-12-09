package world

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type SceneDeploymentsHandler struct { Store SceneDeploymentStore }

func (h SceneDeploymentsHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/me/scene-deployments", auth.Middleware(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/v1/me/scene-deployments", auth.Middleware(http.HandlerFunc(h.listMine)))
	mux.Handle("PATCH /api/v1/me/scene-deployments/{deploymentID}", auth.Middleware(http.HandlerFunc(h.update)))
	mux.Handle("DELETE /api/v1/me/scene-deployments/{deploymentID}", auth.Middleware(http.HandlerFunc(h.remove)))
	mux.Handle("GET /api/v1/scene-deployments/resolve", auth.Middleware(http.HandlerFunc(h.resolve)))
}

func (h SceneDeploymentsHandler) create(w http.ResponseWriter, r *http.Request) {
	var in CreateSceneDeploymentInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	in.Name, in.GridID = strings.TrimSpace(in.Name), strings.TrimSpace(in.GridID)
	if err := validateSceneDeploymentInput(in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_scene_deployment", err.Error())
		return
	}
	principal, _ := identity.FromContext(r.Context())
	item, err := h.Store.CreateSceneDeployment(r.Context(), principal.UserID, in)
	switch {
	case errors.Is(err, ErrInvalidSceneDeployment):
		writeError(w, http.StatusBadRequest, "invalid_scene_deployment", "deployment identity and SL volume are invalid")
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "target world or published source package not found")
	case errors.Is(err, ErrSceneDeploymentForbidden):
		writeError(w, http.StatusForbidden, "deployment_forbidden", "you must manage the target world and hold an active license to deploy this Scene")
	case errors.Is(err, ErrSceneDeploymentConflict):
		writeError(w, http.StatusConflict, "deployment_conflict", "this SL Skybox is already registered")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not create Scene deployment")
	default:
		writeJSON(w, http.StatusCreated, item)
	}
}

func (h SceneDeploymentsHandler) listMine(w http.ResponseWriter, r *http.Request) {
	principal, _ := identity.FromContext(r.Context())
	items, err := h.Store.ListMySceneDeployments(r.Context(), principal.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not list Scene deployments")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h SceneDeploymentsHandler) update(w http.ResponseWriter, r *http.Request) {
	deploymentID := r.PathValue("deploymentID")
	if !uuidPattern.MatchString(deploymentID) {
		writeError(w, http.StatusBadRequest, "invalid_deployment_id", "deploymentID must be a UUID")
		return
	}
	var in UpdateSceneDeploymentInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	principal, _ := identity.FromContext(r.Context())
	item, err := h.Store.UpdateSceneDeployment(r.Context(), principal.UserID, deploymentID, in)
	switch {
	case errors.Is(err, ErrInvalidSceneDeployment):
		writeError(w, http.StatusBadRequest, "invalid_scene_deployment", "deployment update or SL bounds are invalid")
	case errors.Is(err, ErrSceneDeploymentNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Scene deployment not found")
	case errors.Is(err, ErrSceneDeploymentStale):
		writeError(w, http.StatusConflict, "revision_conflict", "deployment changed; reload before saving")
	case errors.Is(err, ErrSceneDeploymentConflict):
		writeError(w, http.StatusConflict, "deployment_conflict", "this SL Skybox is already registered")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not update Scene deployment")
	default:
		writeJSON(w, http.StatusOK, item)
	}
}

func (h SceneDeploymentsHandler) remove(w http.ResponseWriter, r *http.Request) {
	deploymentID := r.PathValue("deploymentID")
	if !uuidPattern.MatchString(deploymentID) {
		writeError(w, http.StatusBadRequest, "invalid_deployment_id", "deploymentID must be a UUID")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	err := h.Store.DeleteSceneDeployment(r.Context(), principal.UserID, deploymentID)
	switch {
	case errors.Is(err, ErrSceneDeploymentNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Scene deployment not found")
	case errors.Is(err, ErrInvalidSceneDeployment):
		writeError(w, http.StatusBadRequest, "invalid_deployment_id", "deploymentID must be a UUID")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not delete Scene deployment")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h SceneDeploymentsHandler) resolve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	gridID, regionID := strings.TrimSpace(q.Get("grid_id")), strings.TrimSpace(q.Get("region_id"))
	regionHandle, errHandle := strconv.ParseInt(q.Get("region_handle"), 10, 64)
	x, errX := strconv.ParseFloat(q.Get("x"), 64)
	y, errY := strconv.ParseFloat(q.Get("y"), 64)
	z, errZ := strconv.ParseFloat(q.Get("z"), 64)
	if errHandle != nil || errX != nil || errY != nil || errZ != nil {
		writeError(w, http.StatusBadRequest, "invalid_sl_position", "grid, region identity, region handle and finite x/y/z coordinates are required")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	item, err := h.Store.ResolveSceneDeployment(r.Context(), principal.UserID, SceneDeploymentPosition{
		GridID: gridID, RegionID: regionID, RegionHandle: regionHandle, X: x, Y: y, Z: z,
	})
	switch {
	case errors.Is(err, ErrInvalidSceneDeployment):
		writeError(w, http.StatusBadRequest, "invalid_sl_position", "grid, region identity, region handle and finite x/y/z coordinates are required")
	case errors.Is(err, ErrSceneDeploymentNotFound):
		writeError(w, http.StatusNotFound, "deployment_not_found", "no accessible Scene deployment contains this SL position")
	case errors.Is(err, ErrSceneDeploymentAmbiguous):
		writeError(w, http.StatusConflict, "ambiguous_deployment", "multiple Scene deployments contain this SL position")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not resolve Scene deployment")
	default:
		writeJSON(w, http.StatusOK, item)
	}
}
