package world

import (
	"errors"
	"net/http"
	"strings"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type CreatorSceneProjectsHandler struct {
	Store CreatorSceneProjectStore
}

func (h CreatorSceneProjectsHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("GET /api/v1/creator/scenes", auth.Middleware(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/creator/scenes", auth.Middleware(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/v1/creator/scenes/{projectID}", auth.Middleware(http.HandlerFunc(h.get)))
	mux.Handle("PUT /api/v1/creator/scenes/{projectID}", auth.Middleware(http.HandlerFunc(h.save)))
	mux.Handle("POST /api/v1/creator/scenes/{projectID}/save-as", auth.Middleware(http.HandlerFunc(h.saveAs)))
}

func validateCreatorProjectMetadata(name, description string) (string, string, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" || len(name) > 120 {
		return "", "", errors.New("name must be 1 to 120 characters")
	}
	if len(description) > 1000 {
		return "", "", errors.New("description must be at most 1000 characters")
	}
	return name, description, nil
}

func (h CreatorSceneProjectsHandler) list(w http.ResponseWriter, r *http.Request) {
	principal, ok := identity.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	items, err := h.Store.ListCreatorSceneProjects(r.Context(), principal.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not list creator scene projects")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h CreatorSceneProjectsHandler) create(w http.ResponseWriter, r *http.Request) {
	var in CreateCreatorSceneInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	in.Name, in.Description, _ = validateCreatorProjectMetadata(in.Name, in.Description)
	if in.Name == "" {
		writeError(w, http.StatusBadRequest, "invalid_name", "name must be 1 to 120 characters")
		return
	}
	if len(in.Description) > 1000 {
		writeError(w, http.StatusBadRequest, "invalid_description", "description must be at most 1000 characters")
		return
	}
	if _, err := validateCreatorSceneDocument(in.Document); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_scene_document", err.Error())
		return
	}
	principal, ok := identity.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	item, err := h.Store.CreateCreatorSceneProject(r.Context(), principal.UserID, in)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not create creator scene project")
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (h CreatorSceneProjectsHandler) get(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !uuidPattern.MatchString(projectID) {
		writeError(w, http.StatusBadRequest, "invalid_project_id", "projectID must be a UUID")
		return
	}
	principal, ok := identity.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	item, err := h.Store.GetCreatorSceneProject(r.Context(), principal.UserID, projectID)
	if errors.Is(err, ErrCreatorSceneNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "creator scene project not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not load creator scene project")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h CreatorSceneProjectsHandler) save(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !uuidPattern.MatchString(projectID) {
		writeError(w, http.StatusBadRequest, "invalid_project_id", "projectID must be a UUID")
		return
	}
	var in SaveCreatorSceneInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if in.ExpectedRevision < 1 {
		writeError(w, http.StatusBadRequest, "invalid_expected_revision", "expected_revision must be a positive revision number")
		return
	}
	if _, err := validateCreatorSceneDocument(in.Document); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_scene_document", err.Error())
		return
	}
	principal, ok := identity.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	item, err := h.Store.SaveCreatorSceneProject(r.Context(), principal.UserID, projectID, in)
	switch {
	case errors.Is(err, ErrCreatorSceneNotFound):
		writeError(w, http.StatusNotFound, "not_found", "creator scene project not found")
	case errors.Is(err, ErrCreatorSceneConflict):
		writeError(w, http.StatusConflict, "revision_conflict", "the source revision is stale; reload before saving")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not save creator scene project")
	default:
		writeJSON(w, http.StatusOK, item)
	}
}

func (h CreatorSceneProjectsHandler) saveAs(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !uuidPattern.MatchString(projectID) {
		writeError(w, http.StatusBadRequest, "invalid_project_id", "projectID must be a UUID")
		return
	}
	var in SaveAsCreatorSceneInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	in.Name, in.Description, _ = validateCreatorProjectMetadata(in.Name, in.Description)
	if in.Name == "" {
		writeError(w, http.StatusBadRequest, "invalid_name", "name must be 1 to 120 characters")
		return
	}
	if len(in.Description) > 1000 {
		writeError(w, http.StatusBadRequest, "invalid_description", "description must be at most 1000 characters")
		return
	}
	if in.SourceRevision < 1 {
		writeError(w, http.StatusBadRequest, "invalid_source_revision", "source_revision must be a positive revision number")
		return
	}
	principal, ok := identity.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	item, err := h.Store.SaveAsCreatorSceneProject(r.Context(), principal.UserID, projectID, in)
	switch {
	case errors.Is(err, ErrCreatorSceneNotFound):
		writeError(w, http.StatusNotFound, "not_found", "source creator scene project not found")
	case errors.Is(err, ErrCreatorSceneConflict):
		writeError(w, http.StatusConflict, "source_revision_unavailable", "the requested source revision is unavailable")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not create Save As project")
	default:
		writeJSON(w, http.StatusCreated, item)
	}
}
