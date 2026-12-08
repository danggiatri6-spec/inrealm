package world

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type fakeSceneClaimStore struct {
	redeemedUser string
	redeemedKey string
	items []ClaimedScene
	err error
}

func (f *fakeSceneClaimStore) RedeemSceneClaimKey(_ context.Context, userID, key string) (ClaimedScene, error) {
	f.redeemedUser, f.redeemedKey = userID, key
	return ClaimedScene{ScenePackageID: "package-1", Name: "Forest"}, f.err
}
func (f *fakeSceneClaimStore) ListClaimedScenes(_ context.Context, userID string) ([]ClaimedScene, error) {
	f.redeemedUser = userID
	return f.items, f.err
}

func TestSceneClaimRedeemUsesAuthenticatedPrincipal(t *testing.T) {
	store := &fakeSceneClaimStore{}
	mux := http.NewServeMux()
	auth := identity.Authenticator{Resolver: identity.DevHeaderResolver{}}
	SceneClaimsHandler{Store: store}.Register(mux, auth)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scene-claims/redeem", strings.NewReader(`{"key":"IRSC-ABCDEFGHIJKLMNOPQRSTUVWXYZ234567ABCDEFGHIJKLMNOPQRSTUVWXYZ2345"}`))
	req.Header.Set("X-Dev-User-ID", "authenticated-user")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	if response.Code != http.StatusCreated { t.Fatalf("status = %d, body=%s", response.Code, response.Body.String()) }
	if store.redeemedUser != "authenticated-user" { t.Fatalf("user must come from auth principal, got %q", store.redeemedUser) }
	if store.redeemedKey == "" { t.Fatal("claim key was not forwarded") }
}

func TestSceneClaimRedeemRejectsUnavailableKey(t *testing.T) {
	store := &fakeSceneClaimStore{err: ErrSceneClaimUnavailable}
	mux := http.NewServeMux()
	auth := identity.Authenticator{Resolver: identity.DevHeaderResolver{}}
	SceneClaimsHandler{Store: store}.Register(mux, auth)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scene-claims/redeem", strings.NewReader(`{"key":"IRSC-ABCDEFGHIJKLMNOPQRSTUVWXYZ234567ABCDEFGHIJKLMNOPQRSTUVWXYZ2345"}`))
	req.Header.Set("X-Dev-User-ID", "authenticated-user")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	if response.Code != http.StatusConflict { t.Fatalf("status = %d, body=%s", response.Code, response.Body.String()) }
}

func TestSceneClaimRedeemRejectsMalformedKey(t *testing.T) {
	store := &fakeSceneClaimStore{}
	mux := http.NewServeMux()
	auth := identity.Authenticator{Resolver: identity.DevHeaderResolver{}}
	SceneClaimsHandler{Store: store}.Register(mux, auth)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scene-claims/redeem", strings.NewReader(`{"key":"not-a-key"}`))
	req.Header.Set("X-Dev-User-ID", "authenticated-user")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	if response.Code != http.StatusBadRequest { t.Fatalf("status = %d, body=%s", response.Code, response.Body.String()) }
	if !errors.Is(store.err, ErrSceneClaimUnavailable) && store.redeemedKey != "" { t.Fatal("malformed key must not reach the store") }
}

func TestMyScenesListsOnlyAuthenticatedUser(t *testing.T) {
	store := &fakeSceneClaimStore{items: []ClaimedScene{{Name: "Forest"}}}
	mux := http.NewServeMux()
	auth := identity.Authenticator{Resolver: identity.DevHeaderResolver{}}
	SceneClaimsHandler{Store: store}.Register(mux, auth)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me/scenes", nil)
	req.Header.Set("X-Dev-User-ID", "scene-owner")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	if response.Code != http.StatusOK { t.Fatalf("status = %d, body=%s", response.Code, response.Body.String()) }
	if store.redeemedUser != "scene-owner" { t.Fatalf("user must come from auth principal, got %q", store.redeemedUser) }
}
