package identity

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

type IdentityLinkHandler struct {
	Provider string
	Verifier IDTokenVerifier
	Store IdentityStore
}

func (h IdentityLinkHandler) Register(mux *http.ServeMux, auth Authenticator) {
	mux.Handle("POST /api/v1/identity/links", auth.Middleware(http.HandlerFunc(h.link)))
}

func (h IdentityLinkHandler) link(w http.ResponseWriter, r *http.Request) {
	if h.Verifier == nil || h.Store == nil || strings.TrimSpace(h.Provider) == "" {
		writeIdentityError(w, http.StatusServiceUnavailable, "identity_link_unavailable")
		return
	}
	principal, ok := FromContext(r.Context())
	if !ok {
		writeIdentityError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var in struct {
		IDToken string `json:"id_token"`
	}
	if err := decoder.Decode(&in); err != nil {
		writeIdentityError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		writeIdentityError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	in.IDToken = strings.TrimSpace(in.IDToken)
	if in.IDToken == "" {
		writeIdentityError(w, http.StatusBadRequest, "id_token_required")
		return
	}
	verified, err := h.Verifier.Verify(r.Context(), in.IDToken)
	if err != nil || verified == nil || strings.TrimSpace(verified.Subject) == "" {
		writeIdentityError(w, http.StatusUnauthorized, "invalid_external_identity_token")
		return
	}
	err = h.Store.Link(r.Context(), principal.UserID, ExternalIdentity{
		Provider: h.Provider,
		Subject: verified.Subject,
		Email: strings.TrimSpace(verified.Email),
		EmailVerified: verified.EmailVerified,
	})
	switch {
	case err == nil:
		writeIdentityJSON(w, http.StatusCreated, map[string]any{"linked": true, "provider": h.Provider})
	case errors.Is(err, ErrIdentityConflict):
		writeIdentityError(w, http.StatusConflict, "identity_already_linked")
	case errors.Is(err, ErrIdentityInactive):
		writeIdentityError(w, http.StatusForbidden, "account_inactive")
	case errors.Is(err, ErrIdentityNotFound):
		writeIdentityError(w, http.StatusNotFound, "account_not_found")
	default:
		writeIdentityError(w, http.StatusInternalServerError, "identity_link_failed")
	}
}

func writeIdentityJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeIdentityError(w http.ResponseWriter, status int, code string) {
	writeIdentityJSON(w, status, map[string]string{"error": code})
}
