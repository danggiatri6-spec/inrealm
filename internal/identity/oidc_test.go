package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

type fakeTokenVerifier struct { token *VerifiedIDToken; err error; got string }
func (f *fakeTokenVerifier) Verify(_ context.Context, raw string) (*VerifiedIDToken, error) {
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

func oidcTestToken(subject, email, name string, verified bool) *VerifiedIDToken {
	return &VerifiedIDToken{Subject:subject, Email:email, Name:name, EmailVerified:verified}
}

func TestOIDCResolverCreatesOnlyVerifiedNewAccounts(t *testing.T) {
	verifier := &fakeTokenVerifier{token:oidcTestToken("provider-sub", "new@example.test", "New Person", true)}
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
	verifier:=&fakeTokenVerifier{token:oidcTestToken("provider-sub", "unverified@example.test", "", false)}
	store:=&fakeIdentityStore{findErr:ErrIdentityNotFound}
	resolver:=&OIDCResolver{Provider:"https://issuer.example.test",Verifier:verifier,Store:store}
	req:=httptest.NewRequest(http.MethodGet,"/",nil); req.Header.Set("Authorization","Bearer token")
	if _,err:=resolver.Resolve(req); !errors.Is(err,ErrUnverifiedEmail) { t.Fatalf("expected unverified email error, got %v",err) }
	if store.created.Subject!="" { t.Fatal("unverified account must not be created") }
}

func TestOIDCResolverAllowsExistingIdentityWithoutEmail(t *testing.T) {
	verifier:=&fakeTokenVerifier{token:oidcTestToken("known-sub", "", "", false)}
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

func signTestIDToken(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	header, err := json.Marshal(map[string]string{"alg":"RS256","typ":"JWT"})
	if err != nil { t.Fatal(err) }
	payload, err := json.Marshal(claims)
	if err != nil { t.Fatal(err) }
	input := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil { t.Fatal(err) }
	return input + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func TestGoOIDCTokenVerifierChecksSignatureIssuerAudienceAndExpiry(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil { t.Fatalf("generate signing key: %v", err) }
	issuer, clientID := "https://issuer.example.test", "inrealm-api"
	now := time.Now().Unix()
	validClaims := map[string]any{
		"iss":issuer, "aud":clientID, "sub":"verified-subject",
		"iat":now, "exp":now+3600, "email":"person@example.test",
		"email_verified":true, "name":"Verified Person",
	}
	verifier := oidc.NewVerifier(issuer, &oidc.StaticKeySet{PublicKeys:[]crypto.PublicKey{&key.PublicKey}}, &oidc.Config{ClientID:clientID})
	adapter := goOIDCTokenVerifier{verifier:verifier}

	token, err := adapter.Verify(context.Background(), signTestIDToken(t, key, validClaims))
	if err != nil { t.Fatalf("valid signed token rejected: %v", err) }
	if token.Subject!="verified-subject" || token.Email!="person@example.test" || !token.EmailVerified || token.Name!="Verified Person" {
		t.Fatalf("unexpected verified claims: %#v", token)
	}

	cases := []struct{name string; mutate func(map[string]any)}{
		{name:"wrong issuer",mutate:func(c map[string]any){c["iss"]="https://attacker.example.test"}},
		{name:"wrong audience",mutate:func(c map[string]any){c["aud"]="another-client"}},
		{name:"expired",mutate:func(c map[string]any){c["exp"]=now-60}},
	}
	for _, tc := range cases {
		t.Run(tc.name,func(t *testing.T){
			claims:=map[string]any{}
			for k,v:=range validClaims { claims[k]=v }
			tc.mutate(claims)
			if _,err:=adapter.Verify(context.Background(),signTestIDToken(t,key,claims)); err==nil {
				t.Fatalf("expected %s token to be rejected",tc.name)
			}
		})
	}

	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil { t.Fatalf("generate attacker key: %v",err) }
	if _,err:=adapter.Verify(context.Background(),signTestIDToken(t,otherKey,validClaims)); err==nil {
		t.Fatal("token signed by an unknown key must be rejected")
	}
}
