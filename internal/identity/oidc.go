package identity

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"net/http"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
)

var ErrInvalidBearerToken = errors.New("invalid bearer token")

// IDTokenVerifier is the narrow verification boundary used by OIDCResolver.
// Production uses go-oidc's verifier, which validates signature and standard claims.
type VerifiedIDToken struct {
	Subject string
	Email string
	EmailVerified bool
	Name string
	PreferredUsername string
	Nonce string
}

type IDTokenVerifier interface {
	Verify(ctx context.Context, rawIDToken string) (*VerifiedIDToken, error)
}

type goOIDCTokenVerifier struct {
	verifier *oidc.IDTokenVerifier
}

func (v goOIDCTokenVerifier) Verify(ctx context.Context, rawIDToken string) (*VerifiedIDToken, error) {
	token, err := v.verifier.Verify(ctx, rawIDToken)
	if err != nil { return nil, err }
	var claims struct {
		Email string `json:"email"`
		EmailVerified bool `json:"email_verified"`
		Name string `json:"name"`
		PreferredUsername string `json:"preferred_username"`
		Nonce string `json:"nonce"`
	}
	if err := token.Claims(&claims); err != nil { return nil, err }
	if strings.TrimSpace(token.Subject) == "" { return nil, ErrInvalidBearerToken }
	return &VerifiedIDToken{
		Subject:token.Subject, Email:claims.Email, EmailVerified:claims.EmailVerified,
		Name:claims.Name, PreferredUsername:claims.PreferredUsername, Nonce:claims.Nonce,
	}, nil
}

type OIDCResolver struct {
	Provider string
	Verifier IDTokenVerifier
	Store    IdentityStore
}

func NewOIDCResolver(ctx context.Context, issuer, clientID string, store IdentityStore) (*OIDCResolver, error) {
	issuer = strings.TrimSpace(issuer)
	clientID = strings.TrimSpace(clientID)
	if issuer == "" || clientID == "" || store == nil {
		return nil, errors.New("OIDC issuer, client ID and identity store are required")
	}
	parsed, err := url.Parse(issuer)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("OIDC issuer must be an absolute HTTPS URL without credentials, query or fragment")
	}
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("discover OIDC provider: %w", err)
	}
	return &OIDCResolver{
		Provider: issuer,
		Verifier: goOIDCTokenVerifier{verifier: provider.Verifier(&oidc.Config{ClientID: clientID})},
		Store: store,
	}, nil
}

func (r *OIDCResolver) Resolve(req *http.Request) (Principal, error) {
	if r == nil || r.Verifier == nil || r.Store == nil || strings.TrimSpace(r.Provider) == "" {
		return Principal{}, ErrUnauthenticated
	}
	parts := strings.Fields(req.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return Principal{}, ErrUnauthenticated
	}
	token, err := r.Verifier.Verify(req.Context(), parts[1])
	if err != nil {
		return Principal{}, ErrInvalidBearerToken
	}
	if token == nil || strings.TrimSpace(token.Subject) == "" {
		return Principal{}, ErrInvalidBearerToken
	}
	userID, err := r.Store.FindUserID(req.Context(), r.Provider, token.Subject)
	if err == nil {
		return Principal{UserID:userID}, nil
	}
	if !errors.Is(err, ErrIdentityNotFound) {
		return Principal{}, fmt.Errorf("resolve OIDC identity: %w", err)
	}
	email := strings.TrimSpace(token.Email)
	if !token.EmailVerified || email == "" {
		return Principal{}, ErrUnverifiedEmail
	}
	displayName := strings.TrimSpace(token.Name)
	if displayName == "" { displayName = strings.TrimSpace(token.PreferredUsername) }
	if displayName == "" { displayName = email }
	userID, err = r.Store.CreateUser(req.Context(), ExternalIdentity{
		Provider:r.Provider, Subject:token.Subject, Email:email,
		EmailVerified:true, DisplayName:displayName,
	})
	if errors.Is(err, ErrIdentityConflict) {
		// Concurrent first login with the same issuer/subject may have won the insert.
		// Re-resolve by subject; never use email as a fallback linking key.
		if resolvedID, resolveErr := r.Store.FindUserID(req.Context(), r.Provider, token.Subject); resolveErr == nil {
			return Principal{UserID:resolvedID}, nil
		}
	}
	if err != nil { return Principal{}, fmt.Errorf("register OIDC identity: %w", err) }
	return Principal{UserID:userID}, nil
}
