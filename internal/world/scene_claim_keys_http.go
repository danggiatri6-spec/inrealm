package world

import (
	"errors"
	"net/http"
	"strings"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type SceneClaimsHandler struct {
	Store SceneClaimStore
}

func (h SceneClaimsHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/scene-claims/redeem", auth.Middleware(http.HandlerFunc(h.redeem)))
	mux.Handle("GET /api/v1/me/scenes", auth.Middleware(http.HandlerFunc(h.list)))
}

func (h SceneClaimsHandler) redeem(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Key string `json:"key"`
	}
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	input.Key = strings.TrimSpace(strings.ToUpper(input.Key))
	if !sceneClaimKeyPattern.MatchString(input.Key) {
		writeError(w, http.StatusBadRequest, "invalid_claim_key", "a valid scene claim key is required")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	item, err := h.Store.RedeemSceneClaimKey(r.Context(), principal.UserID, input.Key)
	switch {
	case errors.Is(err, ErrSceneClaimInvalid):
		writeError(w, http.StatusBadRequest, "invalid_claim_key", "scene claim key format is invalid")
	case errors.Is(err, ErrSceneClaimUnavailable):
		writeError(w, http.StatusConflict, "claim_unavailable", "scene claim key is expired, revoked, already claimed, or no longer available")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "could not redeem scene claim key")
	default:
		writeJSON(w, http.StatusCreated, item)
	}
}

func (h SceneClaimsHandler) list(w http.ResponseWriter, r *http.Request) {
	principal, _ := identity.FromContext(r.Context())
	items, err := h.Store.ListClaimedScenes(r.Context(), principal.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not list claimed scenes")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
