package identity

import (
	"context"
	"net/http"
	"strings"
)

type Principal struct { UserID string }

type contextKey struct{}

func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, contextKey{}, principal)
}

func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(contextKey{}).(Principal)
	return p, ok && p.UserID != ""
}

type Resolver interface {
	Resolve(*http.Request) (Principal, error)
}

// DevHeaderResolver is deliberately opt-in and must never be enabled on a public deployment.
// It trusts a local development header instead of performing real authentication.
type DevHeaderResolver struct{}

func (DevHeaderResolver) Resolve(r *http.Request) (Principal, error) {
	id := strings.TrimSpace(r.Header.Get("X-InRealm-Dev-User-ID"))
	if id == "" { return Principal{}, ErrUnauthenticated }
	return Principal{UserID: id}, nil
}

type Authenticator struct { Resolver Resolver }

func (a Authenticator) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.Resolver == nil {
			http.Error(w, `{"error":"authentication_not_configured"}`, http.StatusUnauthorized)
			return
		}
		p, err := a.Resolver.Resolve(r)
		if err != nil || p.UserID == "" {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
	})
}

type MultiResolver struct { Resolvers []Resolver }

func (m MultiResolver) Resolve(r *http.Request) (Principal, error) {
	var lastErr error = ErrUnauthenticated
	for _, resolver := range m.Resolvers {
		if resolver == nil { continue }
		principal, err := resolver.Resolve(r)
		if err == nil && principal.UserID != "" { return principal, nil }
		if err != nil { lastErr = err }
	}
	return Principal{}, lastErr
}
