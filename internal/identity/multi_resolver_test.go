package identity

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

type fixedResolver struct { principal Principal; err error }
func (f fixedResolver) Resolve(*http.Request) (Principal,error) { return f.principal,f.err }

func TestMultiResolverAcceptsFirstValidAuthenticationMechanism(t *testing.T) {
	req:=httptest.NewRequest("GET","/",nil)
	resolver:=MultiResolver{Resolvers:[]Resolver{
		fixedResolver{err:ErrSessionNotFound},
		fixedResolver{principal:Principal{UserID:"oidc-user"}},
	}}
	got,err:=resolver.Resolve(req)
	if err!=nil || got.UserID!="oidc-user" { t.Fatalf("Resolve()=%#v,%v",got,err) }
}
