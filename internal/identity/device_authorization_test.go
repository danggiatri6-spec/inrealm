package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type fakeDeviceAuthorizationStore struct {
	createdDeviceCode string
	createdUserCode string
	createdExpiry time.Time
	createdInterval int
	lookupID string
	approvedID string
	approvedUserID string
	deniedID string
	allowed bool
	pair TokenPair
	pollError string
	pollInterval int
	pollErr error
}

func (s *fakeDeviceAuthorizationStore) Create(_ context.Context, clientID, deviceCode, userCode string, expiry time.Time, interval int) (string, error) {
	s.createdDeviceCode, s.createdUserCode, s.createdExpiry, s.createdInterval = deviceCode, userCode, expiry, interval
	_ = clientID
	return "11111111-1111-4111-8111-111111111111", nil
}
func (s *fakeDeviceAuthorizationStore) LookupUserCode(_ context.Context, code string) (string, error) {
	if normalizeUserCode(code) != normalizeUserCode(s.createdUserCode) || s.lookupID == "" {
		return "", ErrDeviceAuthorizationNotFound
	}
	return s.lookupID, nil
}
func (s *fakeDeviceAuthorizationStore) Approve(_ context.Context, id, userID string) error {
	s.approvedID, s.approvedUserID = id, userID
	return nil
}
func (s *fakeDeviceAuthorizationStore) Deny(_ context.Context, id string) error {
	s.deniedID = id
	return nil
}
func (s *fakeDeviceAuthorizationStore) AllowVerificationAttempt(context.Context, string, time.Time) (bool, error) {
	return s.allowed, nil
}
func (s *fakeDeviceAuthorizationStore) Poll(context.Context, string, string, time.Time, time.Duration, time.Duration) (TokenPair, string, int, error) {
	return s.pair, s.pollError, s.pollInterval, s.pollErr
}

func TestNewUserCodeHasEightBase32Characters(t *testing.T) {
	code, err := newUserCode()
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 9 || code[4] != '-' || len(normalizeUserCode(code)) != 8 {
		t.Fatalf("unexpected user code format %q", code)
	}
	for _, ch := range normalizeUserCode(code) {
		if !strings.ContainsRune("0123456789ABCDEFGHJKMNPQRSTVWXYZ", ch) {
			t.Fatalf("unexpected character %q in user code %q", ch, code)
		}
	}
}

func TestDeviceAuthorizationCreateEndpoint(t *testing.T) {
	store := &fakeDeviceAuthorizationStore{}
	mux := http.NewServeMux()
	(DeviceAuthorizationHandler{Store: store, ClientID: "sl-hybrid-viewer", PublicBaseURL: "https://inrealm.example.test"}).Register(mux)
	rec := httptest.NewRecorder()
	createForm := url.Values{"client_id": {"sl-hybrid-viewer"}}
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/device/code", strings.NewReader(createForm.Encode()))
	createReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mux.ServeHTTP(rec, createReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var response struct {
		DeviceCode string `json:"device_code"`
		UserCode string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		ExpiresIn int `json:"expires_in"`
		Interval int `json:"interval"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.DeviceCode == "" || response.UserCode == "" || response.VerificationURI != "https://inrealm.example.test/api/v1/auth/device/verify/primary" {
		t.Fatalf("unexpected device authorization response: %#v", response)
	}
	if response.ExpiresIn != 600 || response.Interval != 5 || store.createdDeviceCode != response.DeviceCode || store.createdUserCode != response.UserCode {
		t.Fatalf("unexpected expiry, interval or persisted values: %#v %#v", response, store)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("device code response must not be cached")
	}
}

func TestDeviceVerificationRequiresCSRFAndCarriesOnlyOpaqueState(t *testing.T) {
	states := &fakeOAuthStates{}
	flow := &fakeOAuthFlow{authorizationURL: "https://issuer.example.test/authorize"}
	store := &fakeDeviceAuthorizationStore{createdUserCode: "ABCD-EFGH", lookupID: "11111111-1111-4111-8111-111111111111", allowed: true}
	mux := http.NewServeMux()
	(OAuthLoginHandler{Registry: flow, States: states, DeviceAuthorizations: store}).Register(mux)

	page := httptest.NewRecorder()
	mux.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/api/v1/auth/device/verify/primary", nil))
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "user_code") {
		t.Fatalf("verification page failed: %d %s", page.Code, page.Body.String())
	}
	var csrf string
	for _, cookie := range page.Result().Cookies() {
		if cookie.Name == "inrealm_device_csrf" {
			csrf = cookie.Value
			if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
				t.Fatal("device verification CSRF cookie is not protected")
			}
		}
	}
	if csrf == "" {
		t.Fatal("CSRF cookie missing")
	}

	form := url.Values{"user_code": {"ABCD-EFGH"}, "csrf_token": {csrf}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/device/verify/primary", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "inrealm_device_csrf", Value: csrf})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), "https://issuer.example.test/authorize?") {
		t.Fatalf("device verification did not start OIDC: %d %s", rec.Code, rec.Body.String())
	}
	if states.login.DeviceAuthorizationID != store.lookupID {
		t.Fatalf("OAuth state was not bound to device grant: %#v", states.login)
	}
	if strings.Contains(rec.Header().Get("Location"), store.createdUserCode) || strings.Contains(rec.Header().Get("Location"), store.lookupID) {
		t.Fatal("user code or device authorization ID leaked into redirect URL")
	}
}

func TestDeviceOAuthCallbackApprovesWithoutReturningTokens(t *testing.T) {
	stateValue := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"
	nonce := "device-flow-nonce"
	states := &fakeOAuthStates{}
	_ = states.Create(context.Background(), stateValue, OAuthLoginState{
		ProviderKey: "primary", NonceHash: OAuthValueHash(nonce), PKCEVerifier: "verifier",
		ExpiresAt: time.Now().Add(time.Minute), DeviceAuthorizationID: "11111111-1111-4111-8111-111111111111",
	})
	flow := &fakeOAuthFlow{verifier: "verifier", issuer: "https://issuer.example.test", token: &VerifiedIDToken{Subject: "subject-1", Nonce: nonce}}
	store := &fakeDeviceAuthorizationStore{}
	sessions := &fakeOAuthSessions{token: "must-not-be-issued"}
	mux := http.NewServeMux()
	(OAuthLoginHandler{
		Registry: flow, States: states, Identities: &fakeOAuthIdentityStore{userID: "user-123"},
		Sessions: sessions, DeviceAuthorizations: store,
	}).Register(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/primary/callback?state="+stateValue+"&code=auth-code", nil)
	req.AddCookie(&http.Cookie{Name: oauthStateCookieName(stateValue), Value: stateValue})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Viewer authorized") {
		t.Fatalf("device approval callback failed: %d %s", rec.Code, rec.Body.String())
	}
	if store.approvedID == "" || store.approvedUserID != "user-123" {
		t.Fatalf("device grant was not bound to verified account: %#v", store)
	}
	if sessions.userID != "" || strings.Contains(rec.Body.String(), "access_token") || strings.Contains(rec.Body.String(), "refresh_token") {
		t.Fatal("browser callback must not receive device access or refresh tokens")
	}
}

func TestDeviceTokenEndpointReturnsPendingErrorWithoutCaching(t *testing.T) {
	store := &fakeDeviceAuthorizationStore{pollError: "authorization_pending", pollInterval: 5}
	mux := http.NewServeMux()
	(DeviceAuthorizationHandler{Store: store, ClientID: "sl-hybrid-viewer", PublicBaseURL: "https://inrealm.example.test"}).Register(mux)
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {"opaque-device-code"}, "client_id": {"sl-hybrid-viewer"}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/device/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected pending response: %d %#v", rec.Code, rec.Header())
	}
	var response map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || response["error"] != "authorization_pending" {
		t.Fatalf("unexpected OAuth error body: %s (%v)", rec.Body.String(), err)
	}
}
