package identity

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

type OAuthCodeFlow interface {
	AuthorizationURL(providerKey, state, nonce, pkceVerifier string) (string, error)
	ExchangeAuthorizationCodeWithIssuer(ctx context.Context, providerKey, code, pkceVerifier string) (string, *VerifiedIDToken, error)
}

type OAuthLoginHandler struct {
	Registry OAuthCodeFlow
	States OAuthLoginStateStore
	Identities IdentityStore
	Sessions SessionStore
	SessionTTL time.Duration
}

func (h OAuthLoginHandler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/auth/oidc/{provider}/start", h.start)
	mux.HandleFunc("GET /api/v1/auth/oidc/{provider}/callback", h.callback)
}

func (h OAuthLoginHandler) start(w http.ResponseWriter, r *http.Request) {
	if h.Registry == nil || h.States == nil {
		writeIdentityError(w, http.StatusServiceUnavailable, "oauth_login_unavailable")
		return
	}
	provider := strings.TrimSpace(r.PathValue("provider"))
	state, err := GenerateOAuthRandomValue(32)
	if err != nil { writeIdentityError(w, http.StatusInternalServerError, "oauth_start_failed"); return }
	nonce, err := GenerateOAuthRandomValue(32)
	if err != nil { writeIdentityError(w, http.StatusInternalServerError, "oauth_start_failed"); return }
	pkceVerifier := oauth2.GenerateVerifier()
	expires := time.Now().Add(10 * time.Minute)
	if err := h.States.Create(r.Context(), state, OAuthLoginState{
		ProviderKey: provider, NonceHash: OAuthValueHash(nonce),
		PKCEVerifier: pkceVerifier, ExpiresAt: expires,
	}); err != nil {
		writeIdentityError(w, http.StatusInternalServerError, "oauth_start_failed")
		return
	}
	target, err := h.Registry.AuthorizationURL(provider, state, nonce, pkceVerifier)
	if err != nil {
		_, _ = h.States.Consume(r.Context(), state)
		writeIdentityError(w, http.StatusNotFound, "oauth_provider_not_available")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.SetCookie(w, &http.Cookie{Name: oauthStateCookieName(state), Value: state, Path: "/api/v1/auth/oidc/" + provider + "/callback", MaxAge: 600, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, target, http.StatusFound)
}

func (h OAuthLoginHandler) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if h.Registry == nil || h.States == nil || h.Identities == nil || h.Sessions == nil {
		writeIdentityError(w, http.StatusServiceUnavailable, "oauth_login_unavailable")
		return
	}
	stateValue := strings.TrimSpace(r.URL.Query().Get("state"))
	if len(stateValue) < 40 || len(stateValue) > 128 {
		writeIdentityError(w, http.StatusBadRequest, "invalid_or_expired_oauth_state")
		return
	}
	cookie, cookieErr := r.Cookie(oauthStateCookieName(stateValue))
	if cookieErr != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(stateValue)) != 1 {
		writeIdentityError(w, http.StatusBadRequest, "oauth_browser_state_mismatch")
		return
	}
	state, err := h.States.Consume(r.Context(), stateValue)
	http.SetCookie(w, &http.Cookie{Name: oauthStateCookieName(stateValue), Value: "", Path: "/api/v1/auth/oidc/" + strings.TrimSpace(r.PathValue("provider")) + "/callback", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	if err != nil || state.ProviderKey != strings.TrimSpace(r.PathValue("provider")) {
		writeIdentityError(w, http.StatusBadRequest, "invalid_or_expired_oauth_state")
		return
	}
	if r.URL.Query().Get("error") != "" {
		writeIdentityError(w, http.StatusUnauthorized, "oauth_authorization_denied")
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		writeIdentityError(w, http.StatusBadRequest, "authorization_code_required")
		return
	}
	issuer, verified, err := h.Registry.ExchangeAuthorizationCodeWithIssuer(r.Context(), state.ProviderKey, code, state.PKCEVerifier)
	if err != nil || verified == nil || strings.TrimSpace(verified.Subject) == "" ||
		subtle.ConstantTimeCompare(state.NonceHash, OAuthValueHash(verified.Nonce)) != 1 {
		writeIdentityError(w, http.StatusUnauthorized, "invalid_oidc_callback")
		return
	}
	userID, err := h.Identities.FindUserID(r.Context(), issuer, verified.Subject)
	if errors.Is(err, ErrIdentityNotFound) {
		email := strings.TrimSpace(verified.Email)
		if !verified.EmailVerified || email == "" {
			writeIdentityError(w, http.StatusForbidden, "verified_email_required")
			return
		}
		displayName := strings.TrimSpace(verified.Name)
		if displayName == "" { displayName = strings.TrimSpace(verified.PreferredUsername) }
		if displayName == "" { displayName = email }
		userID, err = h.Identities.CreateUser(r.Context(), ExternalIdentity{
			Provider: issuer, Subject: verified.Subject, Email: email,
			EmailVerified: true, DisplayName: displayName,
		})
		if errors.Is(err, ErrIdentityConflict) {
			userID, err = h.Identities.FindUserID(r.Context(), issuer, verified.Subject)
		}
	}
	if err != nil || userID == "" {
		writeIdentityError(w, http.StatusUnauthorized, "identity_resolution_failed")
		return
	}
	ttl := h.SessionTTL
	if ttl <= 0 || ttl > time.Hour { ttl = DefaultAccessTokenTTL }
	now := time.Now()
	if rotating, ok := h.Sessions.(RefreshSessionStore); ok {
		pair, err := rotating.CreateWithRefresh(r.Context(), userID, now.Add(ttl), now.Add(DefaultRefreshTokenTTL))
		if err != nil { writeIdentityError(w, http.StatusInternalServerError, "session_creation_failed"); return }
		writeIdentityJSON(w, http.StatusOK, map[string]any{
			"access_token": pair.AccessToken, "refresh_token": pair.RefreshToken,
			"token_type": "Bearer", "expires_at": pair.AccessExpiresAt.Format(time.RFC3339),
			"refresh_expires_at": pair.RefreshExpiresAt.Format(time.RFC3339),
		})
		return
	}
	expires := now.Add(ttl)
	sessionToken, err := h.Sessions.Create(r.Context(), userID, expires)
	if err != nil { writeIdentityError(w, http.StatusInternalServerError, "session_creation_failed"); return }
	writeIdentityJSON(w, http.StatusOK, map[string]any{"access_token": sessionToken, "token_type": "Bearer", "expires_at": expires.UTC().Format(time.RFC3339)})
}

type SessionLogoutHandler struct { Sessions SessionStore }

func (h SessionLogoutHandler) Register(mux *http.ServeMux, auth Authenticator) {
	mux.Handle("POST /api/v1/auth/logout", auth.Middleware(http.HandlerFunc(h.logout)))
}

func (h SessionLogoutHandler) logout(w http.ResponseWriter, r *http.Request) {
	if h.Sessions == nil { writeIdentityError(w, http.StatusServiceUnavailable, "session_store_unavailable"); return }
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		writeIdentityError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.Sessions.Revoke(r.Context(), parts[1]); err != nil {
		if errors.Is(err, ErrSessionNotFound) { writeIdentityError(w, http.StatusUnauthorized, "invalid_session"); return }
		writeIdentityError(w, http.StatusInternalServerError, "session_revoke_failed")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}


func oauthStateCookieName(state string) string {
	return "inrealm_oauth_state_" + state
}
