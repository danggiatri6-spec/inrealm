package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coreos/go-oidc/v3/oidc"
)

type fakeTokenVerifier struct { token *oidc.IDToken; err error; got string }
func (f *fakeTokenVerifier) Verify(_ context.Context, raw string) (*oidc.IDToken, error) {
	f.got = raw
	return f.token, f.err
}

type fakeIdentityStore struct {
	userID string
	findErr error
	created ExternalIdentity
	createErr error
}
func (f *fakeIdentityStore) FindUserID(context.Context, string, string) (string, error) { return f.userID, f.findErr }
func (f *fakeIdentityStore) CreateUser(_ context.Context, in ExternalIdentity) (string,error) { f.created=in; return "new-user",f.createErr }
func (f *fakeIdentityStore) Link(context.Context, string, ExternalIdentity) error { return nil }

func oidcTestToken(subject string, claims any) *oidc.IDToken {
	raw,_ := json.Marshal(claims)
	return &oidc.IDToken{Subject:subject, Claims:raw}
}

func TestOIDCResolverCreatesOnlyVerifiedNewAccounts(t *testing.T) {
	verifier := &fakeTokenVerifier{token:oidcTestToken("provider-sub", map[string]any{
		"email":"new@example.test","email_verified":true,"name":"New Person",
	})}
	store := &fakeIdentityStore{findErr:ErrIdentityNotFound}
	resolver := &OIDCResolver{Provider:"https://issuer.example.test",Verifier:verifier,Store:store}
	req:=httptest.NewRequest(http.MethodGet,"/",nil)
	req.Header.Set("Authorization","Bearer signed-token")
	principal,err:=resolver.Resolve(req)
	if err!=nil { t.Fatalf("resolve: %v",err) }
	if principal.UserID!="new-user" || verifier.got!="signed-token" { t.Fatalf("unexpected principal/token: %#v %q",principal,verifier.got) }
	if store.created.Provider!="https://issuer.example.test" || store.created.Subject!="provider-sub" || !store.created.EmailVerified || store.created.DisplayName!="New Person" {
		t.Fatalf("unexpected registration identity: %#v",store.created)
	}
}

func TestOIDCResolverRejectsUnverifiedEmailForNewAccount(t *testing.T) {
	verifier:=&fakeTokenVerifier{token:oidcTestToken("provider-sub",map[string]any{"email":"unverified@example.test","email_verified":false})}
	store:=&fakeIdentityStore{findErr:ErrIdentityNotFound}
	resolver:=&OIDCResolver{Provider:"https://issuer.example.test",Verifier:verifier,Store:store}
	req:=httptest.NewRequest(http.MethodGet,"/",nil); req.Header.Set("Authorization","Bearer token")
	if _,err:=resolver.Resolve(req); !errors.Is(err,ErrUnverifiedEmail) { t.Fatalf("expected unverified email error, got %v",err) }
	if store.created.Subject!="" { t.Fatal("unverified account must not be created") }
}

func TestOIDCResolverAllowsExistingIdentityWithoutEmail(t *testing.T) {
	verifier:=&fakeTokenVerifier{token:oidcTestToken("known-sub",map[string]any{})}
	store:=&fakeIdentityStore{userID:"existing-user"}
	resolver:=&OIDCResolver{Provider:"https://issuer.example.test",Verifier:verifier,Store:store}
	req:=httptest.NewRequest(http.MethodGet,"/",nil); req.Header.Set("Authorization","Bearer token")
	principal,err:=resolver.Resolve(req)
	if err!=nil || principal.UserID!="existing-user" { t.Fatalf("existing identity should resolve without email: %#v %v",principal,err) }
}

func TestOIDCResolverRejectsInvalidAuthorization(t *testing.T) {
	resolver:=&OIDCResolver{Provider:"https://issuer.example.test",Verifier:&fakeTokenVerifier{},Store:&fakeIdentityStore{}}
	for _,header:=range []string{"","Basic abc","Bearer","Bearer a b"} {
		req:=httptest.NewRequest(http.MethodGet,"/",nil); req.Header.Set("Authorization",header)
		if _,err:=resolver.Resolve(req); !errors.Is(err,ErrUnauthenticated) { t.Fatalf("header %q: expected unauthenticated, got %v",header,err) }
	}
}

func TestOIDCResolverRejectsInvalidToken(t *testing.T) {
	resolver:=&OIDCResolver{Provider:"https://issuer.example.test",Verifier:&fakeTokenVerifier{err:errors.New("bad signature")},Store:&fakeIdentityStore{}}
	req:=httptest.NewRequest(http.MethodGet,"/",nil); req.Header.Set("Authorization","Bearer forged")
	if _,err:=resolver.Resolve(req); !errors.Is(err,ErrInvalidBearerToken) { t.Fatalf("expected invalid token, got %v",err) }
}

func TestNewOIDCResolverRequiresHTTPSIssuer(t *testing.T) {
	if _, err := NewOIDCResolver(context.Background(), "http://issuer.example.test", "client", &fakeIdentityStore{}); err == nil {
		t.Fatal("expected non-HTTPS issuer to be rejected")
	}
	if _, err := NewOIDCResolver(context.Background(), "https://issuer.example.test", "", &fakeIdentityStore{}); err == nil {
		t.Fatal("expected missing client ID to be rejected")
	}
	if _, err := NewOIDCResolver(context.Background(), "https://issuer.example.test", "client", nil); err == nil {
		t.Fatal("expected missing identity store to be rejected")
	}
}
