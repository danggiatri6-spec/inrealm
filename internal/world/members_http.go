package world

import (
	"errors"
	"net/http"
	"strings"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type MembersHandler struct { Store MemberStore }

func (h MembersHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("GET /api/v1/worlds/{worldID}/members", auth.Middleware(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/worlds/{worldID}/members", auth.Middleware(http.HandlerFunc(h.add)))
	mux.Handle("DELETE /api/v1/worlds/{worldID}/members/{userID}", auth.Middleware(http.HandlerFunc(h.remove)))
}

func (h MembersHandler) list(w http.ResponseWriter, r *http.Request) {
	worldID := r.PathValue("worldID")
	if !uuidPattern.MatchString(worldID) { writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID"); return }
	actor, _ := identity.FromContext(r.Context())
	items, err := h.Store.ListMembers(r.Context(), actor.UserID, worldID)
	switch {
	case errors.Is(err, ErrNotFound): writeError(w, http.StatusNotFound, "not_found", "world not found")
	case errors.Is(err, ErrMemberForbidden): writeError(w, http.StatusForbidden, "forbidden", "only owner or admin can manage members")
	case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not list members")
	default: writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func (h MembersHandler) add(w http.ResponseWriter, r *http.Request) {
	worldID := r.PathValue("worldID")
	if !uuidPattern.MatchString(worldID) { writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID"); return }
	var in struct { UserID string `json:"user_id"`; Role string `json:"role"` }
	if err := decodeJSON(w, r, &in); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
	in.UserID = strings.TrimSpace(in.UserID)
	in.Role = strings.TrimSpace(in.Role)
	if !uuidPattern.MatchString(in.UserID) { writeError(w, http.StatusBadRequest, "invalid_user_id", "user_id must be a UUID"); return }
	if in.Role != "admin" && in.Role != "editor" && in.Role != "resident" && in.Role != "visitor" {
		writeError(w, http.StatusBadRequest, "invalid_role", "role must be admin, editor, resident or visitor"); return
	}
	actor, _ := identity.FromContext(r.Context())
	member, err := h.Store.AddMember(r.Context(), actor.UserID, worldID, in.UserID, in.Role)
	switch {
	case errors.Is(err, ErrNotFound): writeError(w, http.StatusNotFound, "not_found", "world not found")
	case errors.Is(err, ErrMemberForbidden): writeError(w, http.StatusForbidden, "forbidden", "only owner or admin can manage members")
	case errors.Is(err, ErrMemberConflict): writeError(w, http.StatusConflict, "member_exists", "user is already a world member")
	case errors.Is(err, ErrMemberNotFound): writeError(w, http.StatusNotFound, "user_not_found", "active target user not found or cannot be assigned as owner")
	case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not add member")
	default: writeJSON(w, http.StatusCreated, member)
	}
}

func (h MembersHandler) remove(w http.ResponseWriter, r *http.Request) {
	worldID, userID := r.PathValue("worldID"), r.PathValue("userID")
	if !uuidPattern.MatchString(worldID) || !uuidPattern.MatchString(userID) { writeError(w, http.StatusBadRequest, "invalid_id", "worldID and userID must be UUIDs"); return }
	actor, _ := identity.FromContext(r.Context())
	err := h.Store.RemoveMember(r.Context(), actor.UserID, worldID, userID)
	switch {
	case errors.Is(err, ErrNotFound): writeError(w, http.StatusNotFound, "not_found", "world not found")
	case errors.Is(err, ErrMemberForbidden): writeError(w, http.StatusForbidden, "forbidden", "only owner or admin can manage members")
	case errors.Is(err, ErrMemberNotFound): writeError(w, http.StatusNotFound, "member_not_found", "member not found or owner membership is protected")
	case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not remove member")
	default: w.WriteHeader(http.StatusNoContent)
	}
}
