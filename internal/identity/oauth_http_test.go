package identity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type fakeOAuthStates struct { value string; login OAuthLoginState; consumed bool }
func (s *fakeOAuthStates) Create(_ context.Context, value string, login OAuthLoginState) error { s.value,s.login,s.consumed=value,login,false; return nil }
func (s *fakeOAuthStates) Consume(_ context.Context, value string) (OAuthLoginState,error) {
	if s.consumed || value!=s.value { return OAuthLoginState{},ErrOAuthStateNotFound }
	s.consumed=true
	return s.login,nil
}
type fakeOAuthFlow struct { nonce,verifier,issuer,authorizationURL string; token *VerifiedIDToken }
func (f *fakeOAuthFlow) AuthorizationURL(_ string,state,nonce,verifier string) (string,error) {
	f.nonce,f.verifier=nonce,verifier
	return f.authorizationURL+"?state="+url.QueryEscape(state)+"&nonce="+url.QueryEscape(nonce)+"&code_challenge=challenge",nil
}
func (f *fakeOAuthFlow) ExchangeAuthorizationCodeWithIssuer(_ context.Context,_,code,verifier string) (string,*VerifiedIDToken,error) {
	if code!="auth-code" || verifier!=f.verifier { return "",nil,ErrInvalidBearerToken }
	return f.issuer,f.token,nil
}
type fakeOAuthIdentityStore struct { userID string; identity ExternalIdentity; findErr,createErr error }
func (s *fakeOAuthIdentityStore) FindUserID(context.Context,string,string) (string,error) { return s.userID,s.findErr }
func (s *fakeOAuthIdentityStore) CreateUser(_ context.Context,i ExternalIdentity) (string,error) {
	s.identity=i
	if s.createErr!=nil { return "",s.createErr }
	s.userID="created-user"
	return s.userID,nil
}
func (s *fakeOAuthIdentityStore) Link(context.Context,string,ExternalIdentity) error { return nil }
type fakeOAuthSessions struct { userID,token string; err error }
func (s *fakeOAuthSessions) Create(_ context.Context,userID string,_ time.Time) (string,error) { s.userID=userID; return s.token,s.err }
func (s *fakeOAuthSessions) Resolve(context.Context,string) (Principal,error) { return Principal{},ErrSessionNotFound }
func (s *fakeOAuthSessions) Revoke(context.Context,string) error { return nil }

func TestOAuthLoginStartUsesStateNonceAndPKCE(t *testing.T) {
	states:=&fakeOAuthStates{}
	flow:=&fakeOAuthFlow{authorizationURL:"https://issuer.example.test/authorize"}
	mux:=http.NewServeMux()
	(OAuthLoginHandler{Registry:flow,States:states}).Register(mux)
	rec:=httptest.NewRecorder()
	mux.ServeHTTP(rec,httptest.NewRequest(http.MethodGet,"/api/v1/auth/oidc/work/start",nil))
	if rec.Code!=http.StatusFound { t.Fatalf("status=%d body=%s",rec.Code,rec.Body.String()) }
	location,err:=url.Parse(rec.Header().Get("Location"))
	if err!=nil { t.Fatal(err) }
	if location.Query().Get("state")!=states.value || flow.nonce=="" || flow.verifier=="" { t.Fatal("OAuth state, nonce or PKCE verifier missing") }
	if len(states.login.NonceHash)!=32 || states.login.ProviderKey!="work" || states.login.PKCEVerifier!=flow.verifier { t.Fatal("login state not persisted correctly") }
	if location.Query().Get("code_challenge")=="" { t.Fatal("PKCE challenge missing") }
	cookies:=rec.Result().Cookies()
	if len(cookies)!=1 || cookies[0].Name!=oauthStateCookieName(states.value) || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite!=http.SameSiteLaxMode { t.Fatal("browser-bound OAuth state cookie missing or insecure") }
}

func TestOAuthLoginCallbackCreatesUserAndFirstPartySession(t *testing.T) {
	states:=&fakeOAuthStates{}
	nonce:="fresh-nonce"
	_ = states.Create(context.Background(),"0123456789abcdefghijklmnopqrstuvwxyzABCDEFG",OAuthLoginState{ProviderKey:"work",NonceHash:OAuthValueHash(nonce),PKCEVerifier:"pkce-verifier",ExpiresAt:time.Now().Add(time.Minute)})
	flow:=&fakeOAuthFlow{verifier:"pkce-verifier",issuer:"https://issuer.example.test",token:&VerifiedIDToken{Subject:"subject-1",Email:"user@example.test",EmailVerified:true,Name:"Example User",Nonce:nonce}}
	identities:=&fakeOAuthIdentityStore{findErr:ErrIdentityNotFound}
	sessions:=&fakeOAuthSessions{token:"opaque-first-party-session"}
	mux:=http.NewServeMux()
	(OAuthLoginHandler{Registry:flow,States:states,Identities:identities,Sessions:sessions}).Register(mux)
	rec:=httptest.NewRecorder()
	req:=httptest.NewRequest(http.MethodGet,"/api/v1/auth/oidc/work/callback?state=0123456789abcdefghijklmnopqrstuvwxyzABCDEFG&code=auth-code",nil)
	req.AddCookie(&http.Cookie{Name:oauthStateCookieName("0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"),Value:"0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"})
	mux.ServeHTTP(rec,req)
	if rec.Code!=http.StatusOK { t.Fatalf("status=%d body=%s",rec.Code,rec.Body.String()) }
	if sessions.userID!="created-user" || identities.identity.Provider!="https://issuer.example.test" || identities.identity.Subject!="subject-1" { t.Fatalf("identity/session mismatch: %#v %#v",identities.identity,sessions) }
	if !strings.Contains(rec.Body.String(),"\"access_token\":\"opaque-first-party-session\"") { t.Fatalf("session token missing: %s",rec.Body.String()) }
	if rec.Header().Get("Cache-Control")!="no-store" { t.Fatal("session response must not be cached") }
}

func TestOAuthLoginCallbackRejectsNonceMismatchAndReplayedState(t *testing.T) {
	states:=&fakeOAuthStates{}
	_ = states.Create(context.Background(),"0123456789abcdefghijklmnopqrstuvwxyzABCDEFG",OAuthLoginState{ProviderKey:"work",NonceHash:OAuthValueHash("expected"),PKCEVerifier:"verifier",ExpiresAt:time.Now().Add(time.Minute)})
	flow:=&fakeOAuthFlow{verifier:"verifier",issuer:"https://issuer.example.test",token:&VerifiedIDToken{Subject:"subject",Nonce:"wrong"}}
	sessions:=&fakeOAuthSessions{token:"should-not-issue"}
	mux:=http.NewServeMux()
	(OAuthLoginHandler{Registry:flow,States:states,Identities:&fakeOAuthIdentityStore{userID:"existing"},Sessions:sessions}).Register(mux)
	rec:=httptest.NewRecorder()
	req:=httptest.NewRequest(http.MethodGet,"/api/v1/auth/oidc/work/callback?state=0123456789abcdefghijklmnopqrstuvwxyzABCDEFG&code=auth-code",nil)
	req.AddCookie(&http.Cookie{Name:oauthStateCookieName("0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"),Value:"0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"})
	mux.ServeHTTP(rec,req)
	if rec.Code!=http.StatusUnauthorized || sessions.userID!="" { t.Fatalf("nonce mismatch must not issue session: status=%d user=%q",rec.Code,sessions.userID) }
	rec=httptest.NewRecorder()
	req=httptest.NewRequest(http.MethodGet,"/api/v1/auth/oidc/work/callback?state=0123456789abcdefghijklmnopqrstuvwxyzABCDEFG&code=auth-code",nil)
	req.AddCookie(&http.Cookie{Name:oauthStateCookieName("0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"),Value:"0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"})
	mux.ServeHTTP(rec,req)
	if rec.Code!=http.StatusBadRequest { t.Fatalf("replayed state status=%d",rec.Code) }
}

func TestOAuthLoginCallbackRequiresVerifiedEmailForNewAccount(t *testing.T) {
	states:=&fakeOAuthStates{}
	_ = states.Create(context.Background(),"0123456789abcdefghijklmnopqrstuvwxyzABCDEFG",OAuthLoginState{ProviderKey:"work",NonceHash:OAuthValueHash("n"),PKCEVerifier:"v",ExpiresAt:time.Now().Add(time.Minute)})
	flow:=&fakeOAuthFlow{verifier:"v",issuer:"https://issuer.example.test",token:&VerifiedIDToken{Subject:"subject",Email:"user@example.test",Nonce:"n"}}
	sessions:=&fakeOAuthSessions{token:"not-issued"}
	mux:=http.NewServeMux()
	(OAuthLoginHandler{Registry:flow,States:states,Identities:&fakeOAuthIdentityStore{findErr:ErrIdentityNotFound},Sessions:sessions}).Register(mux)
	rec:=httptest.NewRecorder()
	req:=httptest.NewRequest(http.MethodGet,"/api/v1/auth/oidc/work/callback?state=0123456789abcdefghijklmnopqrstuvwxyzABCDEFG&code=auth-code",nil)
	req.AddCookie(&http.Cookie{Name:oauthStateCookieName("0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"),Value:"0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"})
	mux.ServeHTTP(rec,req)
	if rec.Code!=http.StatusForbidden || sessions.userID!="" { t.Fatalf("unverified email must not issue session: status=%d",rec.Code) }
}

func TestOAuthCallbackRequiresBrowserBoundStateCookie(t *testing.T) {
	stateValue := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"
	states := &fakeOAuthStates{}
	_ = states.Create(context.Background(), stateValue, OAuthLoginState{
		ProviderKey: "work", NonceHash: OAuthValueHash("nonce"),
		PKCEVerifier: "verifier", ExpiresAt: time.Now().Add(time.Minute),
	})
	mux := http.NewServeMux()
	(OAuthLoginHandler{Registry: &fakeOAuthFlow{}, States: states, Identities: &fakeOAuthIdentityStore{}, Sessions: &fakeOAuthSessions{}}).Register(mux)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/work/callback?state="+stateValue+"&code=auth-code", nil)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || states.consumed {
		t.Fatalf("callback without initiating browser cookie must not consume state: status=%d consumed=%v", rec.Code, states.consumed)
	}
}
