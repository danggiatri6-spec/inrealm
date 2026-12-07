package identity

import (
	"context"
	"crypto/subtle"
	"errors"
	"html/template"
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
	DeviceAuthorizations DeviceAuthorizationStore
	SessionTTL time.Duration
}

func (h OAuthLoginHandler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/auth/oidc/{provider}/start", h.start)
	mux.HandleFunc("GET /api/v1/auth/oidc/{provider}/callback", h.callback)
	mux.HandleFunc("GET /api/v1/auth/device/verify/{provider}", h.deviceVerifyPage)
	mux.HandleFunc("POST /api/v1/auth/device/verify/{provider}", h.deviceVerifyStart)
}

func (h OAuthLoginHandler) start(w http.ResponseWriter, r *http.Request) {
	h.beginAuthorization(w, r, strings.TrimSpace(r.PathValue("provider")), "")
}

func (h OAuthLoginHandler) beginAuthorization(w http.ResponseWriter, r *http.Request, provider, deviceAuthorizationID string) {
	if h.Registry == nil || h.States == nil || !providerKeyPattern.MatchString(provider) {
		writeIdentityError(w, http.StatusServiceUnavailable, "oauth_login_unavailable")
		return
	}
	state, err := GenerateOAuthRandomValue(32)
	if err != nil { writeIdentityError(w, http.StatusInternalServerError, "oauth_start_failed"); return }
	nonce, err := GenerateOAuthRandomValue(32)
	if err != nil { writeIdentityError(w, http.StatusInternalServerError, "oauth_start_failed"); return }
	pkceVerifier := oauth2.GenerateVerifier()
	expires := time.Now().Add(10 * time.Minute)
	if err := h.States.Create(r.Context(), state, OAuthLoginState{
		ProviderKey: provider, NonceHash: OAuthValueHash(nonce),
		PKCEVerifier: pkceVerifier, ExpiresAt: expires,
		DeviceAuthorizationID: deviceAuthorizationID,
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

func (h OAuthLoginHandler) deviceVerifyPage(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(r.PathValue("provider"))
	if h.DeviceAuthorizations == nil || h.Registry == nil || h.States == nil || !providerKeyPattern.MatchString(provider) {
		writeIdentityError(w, http.StatusServiceUnavailable, "device_authorization_unavailable")
		return
	}
	csrf, err := GenerateOAuthRandomValue(32)
	if err != nil {
		writeIdentityError(w, http.StatusInternalServerError, "device_verification_unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	http.SetCookie(w, &http.Cookie{Name: "inrealm_device_csrf", Value: csrf, Path: "/api/v1/auth/device/verify/", MaxAge: 600, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := template.Must(template.New("device-verify").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Authorize InRealm Viewer</title></head><body><main><h1>Authorize InRealm Viewer</h1><p>Enter the one-time code shown in your Viewer. You will then sign in with your configured account provider to approve this device.</p><form method="post" action="/api/v1/auth/device/verify/{{.Provider}}"><label for="user_code">Device code</label><input id="user_code" name="user_code" autocomplete="one-time-code" autocapitalize="characters" required maxlength="9"><input type="hidden" name="csrf_token" value="{{.CSRF}}"><button type="submit">Continue and authorize</button></form></main></body></html>`))
	_ = page.Execute(w, map[string]string{"Provider": provider, "CSRF": csrf})
}

func (h OAuthLoginHandler) deviceVerifyStart(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(r.PathValue("provider"))
	if h.DeviceAuthorizations == nil || h.Registry == nil || h.States == nil || !providerKeyPattern.MatchString(provider) {
		writeIdentityError(w, http.StatusServiceUnavailable, "device_authorization_unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if !parseDeviceForm(w, r, 4096) || len(r.PostForm) != 2 {
		writeIdentityError(w, http.StatusBadRequest, "invalid_device_verification")
		return
	}
	userCode, userCodeOK := singleFormValue(r, "user_code")
	csrfToken, csrfTokenOK := singleFormValue(r, "csrf_token")
	if !userCodeOK || !csrfTokenOK {
		writeIdentityError(w, http.StatusBadRequest, "invalid_device_verification")
		return
	}
	cookie, err := r.Cookie("inrealm_device_csrf")
	if err != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(csrfToken)) != 1 {
		writeIdentityError(w, http.StatusBadRequest, "invalid_device_verification")
		return
	}
	allowed, err := h.DeviceAuthorizations.AllowVerificationAttempt(r.Context(), r.RemoteAddr, time.Now())
	if err != nil {
		writeIdentityError(w, http.StatusServiceUnavailable, "device_verification_unavailable")
		return
	}
	if !allowed {
		writeIdentityError(w, http.StatusTooManyRequests, "device_verification_rate_limited")
		return
	}
	deviceID, err := h.DeviceAuthorizations.LookupUserCode(r.Context(), userCode)
	if err != nil {
		writeIdentityError(w, http.StatusBadRequest, "invalid_or_expired_device_code")
		return
	}
	h.beginAuthorization(w, r, provider, deviceID)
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
		if state.DeviceAuthorizationID != "" && h.DeviceAuthorizations != nil {
			_ = h.DeviceAuthorizations.Deny(r.Context(), state.DeviceAuthorizationID)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'none'")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<!doctype html><html><body><h1>Device authorization cancelled</h1><p>You can close this page and return to your Viewer.</p></body></html>"))
			return
		}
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
	if state.DeviceAuthorizationID != "" {
		if h.DeviceAuthorizations == nil {
			writeIdentityError(w, http.StatusServiceUnavailable, "device_authorization_unavailable")
			return
		}
		if err := h.DeviceAuthorizations.Approve(r.Context(), state.DeviceAuthorizationID, userID); err != nil {
			writeIdentityError(w, http.StatusBadRequest, "device_authorization_expired")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<!doctype html><html><body><h1>Viewer authorized</h1><p>You can close this page and return to your Viewer.</p></body></html>"))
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
