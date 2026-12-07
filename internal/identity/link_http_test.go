package identity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type linkTestVerifier struct {
	token *VerifiedIDToken
	err error
	got string
}
func (v *linkTestVerifier) Verify(_ context.Context, raw string) (*VerifiedIDToken, error) {
	v.got = raw
	return v.token, v.err
}

type linkTestStore struct {
	userID string
	external ExternalIdentity
	err error
}
func (s *linkTestStore) FindUserID(context.Context, string, string) (string, error) {
	return "", ErrIdentityNotFound
}
func (s *linkTestStore) CreateUser(context.Context, ExternalIdentity) (string, error) {
	return "", errors.New("not used")
}
func (s *linkTestStore) Link(_ context.Context, userID string, external ExternalIdentity) error {
	s.userID, s.external = userID, external
	return s.err
}

func TestIdentityLinkHandlerBindsVerifiedSubjectToAuthenticatedPrincipal(t *testing.T) {
	verifier := &linkTestVerifier{token: &VerifiedIDToken{
		Subject: "provider-subject", Email: "linked@example.test", EmailVerified: true,
	}}
	store := &linkTestStore{}
	mux := http.NewServeMux()
	IdentityLinkHandler{Provider:"https://issuer.example.test", Verifier:verifier, Store:store}.Register(
		mux, Authenticator{Resolver: DevHeaderResolver{}},
	)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/identity/links", strings.NewReader(`{"id_token":"signed-second-token"}`))
	req.Header.Set("X-InRealm-Dev-User-ID", "authenticated-user")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if verifier.got != "signed-second-token" || store.userID != "authenticated-user" {
		t.Fatalf("token or authenticated principal not passed to verifier/store: token=%q user=%q", verifier.got, store.userID)
	}
	if store.external.Provider != "https://issuer.example.test" || store.external.Subject != "provider-subject" {
		t.Fatalf("untrusted identity fields were not derived from verified claims: %#v", store.external)
	}
}

func TestIdentityLinkHandlerRejectsInvalidTokenAndConflicts(t *testing.T) {
	tests := []struct {
		name string
		verifier *linkTestVerifier
		storeErr error
		want int
	}{
		{name:"invalid token", verifier:&linkTestVerifier{err:errors.New("bad signature")}, want:http.StatusUnauthorized},
		{name:"already linked", verifier:&linkTestVerifier{token:&VerifiedIDToken{Subject:"taken"}}, storeErr:ErrIdentityConflict, want:http.StatusConflict},
		{name:"inactive account", verifier:&linkTestVerifier{token:&VerifiedIDToken{Subject:"suspended"}}, storeErr:ErrIdentityInactive, want:http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mux:=http.NewServeMux()
			IdentityLinkHandler{Provider:"https://issuer.example.test",Verifier:tc.verifier,Store:&linkTestStore{err:tc.storeErr}}.Register(mux,Authenticator{Resolver:DevHeaderResolver{}})
			req:=httptest.NewRequest(http.MethodPost,"/api/v1/identity/links",strings.NewReader(`{"id_token":"token"}`))
			req.Header.Set("X-InRealm-Dev-User-ID","user-1")
			rec:=httptest.NewRecorder()
			mux.ServeHTTP(rec,req)
			if rec.Code!=tc.want { t.Fatalf("status=%d want=%d body=%s",rec.Code,tc.want,rec.Body.String()) }
		})
	}
}

func TestIdentityLinkHandlerRequiresAuthenticationAndStrictBody(t *testing.T) {
	mux:=http.NewServeMux()
	IdentityLinkHandler{Provider:"https://issuer.example.test",Verifier:&linkTestVerifier{token:&VerifiedIDToken{Subject:"sub"}},Store:&linkTestStore{}}.Register(mux,Authenticator{Resolver:DevHeaderResolver{}})
	cases:=[]struct{header,body string; want int}{
		{header:"",body:`{"id_token":"token"}`,want:http.StatusUnauthorized},
		{header:"user",body:`{"id_token":"token","user_id":"victim"}`,want:http.StatusBadRequest},
		{header:"user",body:`{}`,want:http.StatusBadRequest},
	}
	for _,tc:=range cases {
		req:=httptest.NewRequest(http.MethodPost,"/api/v1/identity/links",strings.NewReader(tc.body))
		if tc.header != "" { req.Header.Set("X-InRealm-Dev-User-ID",tc.header) }
		rec:=httptest.NewRecorder()
		mux.ServeHTTP(rec,req)
		if rec.Code!=tc.want { t.Fatalf("status=%d want=%d body=%s",rec.Code,tc.want,rec.Body.String()) }
	}
}
