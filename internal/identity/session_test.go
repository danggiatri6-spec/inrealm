package identity

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeSessionStore struct { principal Principal; token string; err error }
func (f fakeSessionStore) Create(context.Context, string, time.Time) (string,error) { return f.token,nil }
func (f fakeSessionStore) Resolve(_ context.Context, token string) (Principal,error) {
	if f.err != nil { return Principal{},f.err }
	if token != f.token { return Principal{},ErrSessionNotFound }
	return f.principal,nil
}
func (f fakeSessionStore) Revoke(context.Context,string) error { return nil }

func TestSessionResolverRequiresBearerSession(t *testing.T) {
	store := fakeSessionStore{principal:Principal{UserID:"user-1"},token:"opaque-session-token"}
	resolver := SessionResolver{Store:store}
	for _, header := range []string{"", "Basic abc", "Bearer", "Bearer one two"} {
		req := httptest.NewRequest("GET","/",nil)
		req.Header.Set("Authorization",header)
		if _,err := resolver.Resolve(req); !errors.Is(err,ErrUnauthenticated) { t.Fatalf("header %q: expected unauthenticated, got %v",header,err) }
	}
	req := httptest.NewRequest("GET","/",nil)
	req.Header.Set("Authorization","Bearer opaque-session-token")
	got,err := resolver.Resolve(req)
	if err != nil || got.UserID != "user-1" { t.Fatalf("Resolve() = %#v, %v",got,err) }
}

func TestSessionResolverPropagatesInvalidSession(t *testing.T) {
	resolver := SessionResolver{Store:fakeSessionStore{err:ErrSessionNotFound}}
	req := httptest.NewRequest("GET","/",nil)
	req.Header.Set("Authorization","Bearer expired-or-revoked")
	if _,err:=resolver.Resolve(req); !errors.Is(err,ErrSessionNotFound) { t.Fatalf("expected invalid session, got %v",err) }
}
