package world

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*package world

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

)
var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}package world

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

)

type Handler struct { Store Store }

func (h Handler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/worlds", auth.Middleware(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/v1/worlds", auth.Middleware(http.HandlerFunc(h.list)))
	mux.Handle("GET /api/v1/worlds/{worldID}", auth.Middleware(http.HandlerFunc(h.get)))
	mux.Handle("PATCH /api/v1/worlds/{worldID}", auth.Middleware(http.HandlerFunc(h.update)))
}

func (h Handler) create(w http.ResponseWriter, r *http.Request) {
	var in CreateInput
	if err := decodeJSON(w, r, &in); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
	in.Slug = strings.TrimSpace(in.Slug)
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if !slugPattern.MatchString(in.Slug) || len(in.Slug) > 80 { writeError(w, 400, "invalid_slug", "slug must be lowercase letters, digits and hyphens (max 80)"); return }
	if in.Name == "" || len(in.Name) > 120 { writeError(w, 400, "invalid_name", "name is required and must be at most 120 characters"); return }
	if len(in.Description) > 2000 { writeError(w, 400, "invalid_description", "description must be at most 2000 characters"); return }
	if in.Type != TypeResident && in.Type != TypeCommercial && in.Type != TypePublic { writeError(w, 400, "invalid_type", "type must be resident, commercial or public"); return }
	p, _ := identity.FromContext(r.Context())
	created, err := h.Store.Create(r.Context(), p.UserID, in)
	if err != nil { if errors.Is(err, ErrConflict) { writeError(w, 409, "world_slug_conflict", "a world with this slug already exists"); return }; if errors.Is(err, ErrForbidden) { writeError(w, 403, "owner_unavailable", "authenticated user cannot own a world"); return }; writeError(w, 500, "internal_error", "could not create world"); return }
	writeJSON(w, http.StatusCreated, created)
}

func (h Handler) list(w http.ResponseWriter, r *http.Request) {
	p, _ := identity.FromContext(r.Context())
	items, err := h.Store.List(r.Context(), p.UserID)
	if err != nil { writeError(w, 500, "internal_error", "could not list worlds"); return }
	writeJSON(w, 200, map[string]any{"items": items})
}

func (h Handler) get(w http.ResponseWriter, r *http.Request) {
	if !uuidPattern.MatchString(r.PathValue("worldID")) { writeError(w, 400, "invalid_world_id", "worldID must be a UUID"); return }
	p, _ := identity.FromContext(r.Context())
	item, err := h.Store.Get(r.Context(), p.UserID, r.PathValue("worldID"))
	if errors.Is(err, ErrNotFound) { writeError(w, 404, "not_found", "world not found"); return }
	if err != nil { writeError(w, 500, "internal_error", "could not load world"); return }
	writeJSON(w, 200, item)
}

func (h Handler) update(w http.ResponseWriter, r *http.Request) {
	var in UpdateInput
	if err := decodeJSON(w, r, &in); err != nil { writeError(w, 400, "invalid_json", err.Error()); return }
	if in.Name == nil && in.Description == nil && in.State == nil { writeError(w, 400, "empty_update", "at least one mutable field is required"); return }
	if in.Name != nil { v := strings.TrimSpace(*in.Name); if v == "" || len(v) > 120 { writeError(w, 400, "invalid_name", "name must be 1 to 120 characters"); return }; in.Name = &v }
	if in.Description != nil && len(*in.Description) > 2000 { writeError(w, 400, "invalid_description", "description must be at most 2000 characters"); return }
	if in.State != nil && *in.State != StateDraft && *in.State != StateActive && *in.State != StateSuspended && *in.State != StateArchived { writeError(w, 400, "invalid_state", "unsupported lifecycle state"); return }
	if !uuidPattern.MatchString(r.PathValue("worldID")) { writeError(w, 400, "invalid_world_id", "worldID must be a UUID"); return }
	p, _ := identity.FromContext(r.Context())
	item, err := h.Store.Update(r.Context(), p.UserID, r.PathValue("worldID"), in)
	if errors.Is(err, ErrNotFound) { writeError(w, 404, "not_found", "world not found"); return }
	if errors.Is(err, ErrForbidden) { writeError(w, 403, "forbidden", "only the world owner can update it"); return }
	if err != nil { writeError(w, 500, "internal_error", "could not update world"); return }
	writeJSON(w, 200, item)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil { return err }
	var extra any
	if err := dec.Decode(&extra); err != io.EOF { return errors.New("request must contain exactly one JSON value") }
	return nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}
