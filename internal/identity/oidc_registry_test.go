package identity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeProviderRegistry struct {
	issuer string
	token *VerifiedIDToken
	err error
	gotProvider string
	gotToken string
}
func (r *fakeProviderRegistry) Verify(_ context.Context, provider, raw string) (string, *VerifiedIDToken, error) {
	r.gotProvider, r.gotToken = provider, raw
	return r.issuer, r.token, r.err
}

func TestOIDCProviderRegistryLinkUsesAllowlistedProviderAndAuthenticatedUser(t *testing.T) {
	registry := &fakeProviderRegistry{issuer:"https://second.example.test", token:&VerifiedIDToken{Subject:"second-subject"}}
	store := &linkTestStore{}
	mux := http.NewServeMux()
	IdentityLinkHandler{Registry:registry, Store:store}.Register(mux, Authenticator{Resolver:DevHeaderResolver{}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/identity/links", strings.NewReader(`{"provider":"work","id_token":"signed-token"}`))
	req.Header.Set("X-InRealm-Dev-User-ID", "principal-user")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated { t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String()) }
	if registry.gotProvider != "work" || registry.gotToken != "signed-token" { t.Fatalf("registry received provider=%q token=%q", registry.gotProvider, registry.gotToken) }
	if store.userID != "principal-user" || store.external.Provider != "https://second.example.test" || store.external.Subject != "second-subject" {
		t.Fatalf("identity was not safely bound: user=%q identity=%#v", store.userID, store.external)
	}
}

func TestOIDCProviderRegistryRejectsUnknownProvider(t *testing.T) {
	registry := &fakeProviderRegistry{err:errors.New("unknown provider")}
	store := &linkTestStore{}
	mux := http.NewServeMux()
	IdentityLinkHandler{Registry:registry, Store:store}.Register(mux, Authenticator{Resolver:DevHeaderResolver{}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/identity/links", strings.NewReader(`{"provider":"untrusted","id_token":"token"}`))
	req.Header.Set("X-InRealm-Dev-User-ID", "principal-user")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized { t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String()) }
	if store.userID != "" { t.Fatalf("store must not be called for an unverified provider") }
}
