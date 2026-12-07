package identity

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
)

// OIDCProviderConfig is an explicit server-side allowlist entry. Clients may
// select only Key; they can never supply an issuer URL or client ID.
type OIDCProviderConfig struct {
	Key string `json:"key"`
	Issuer string `json:"issuer"`
	ClientID string `json:"client_id"`
}

type registeredOIDCProvider struct {
	issuer string
	verifier IDTokenVerifier
}

// IDTokenProviderRegistry verifies a token only against a configured provider.
type IDTokenProviderRegistry interface {
	Verify(ctx context.Context, providerKey, rawIDToken string) (issuer string, token *VerifiedIDToken, err error)
}

type OIDCProviderRegistry struct {
	providers map[string]registeredOIDCProvider
}

var providerKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func NewOIDCProviderRegistry(ctx context.Context, configs []OIDCProviderConfig) (*OIDCProviderRegistry, error) {
	if len(configs) == 0 {
		return nil, errors.New("at least one OIDC provider is required")
	}
	registry := &OIDCProviderRegistry{providers: make(map[string]registeredOIDCProvider, len(configs))}
	issuers := make(map[string]struct{}, len(configs))
	for _, config := range configs {
		key := strings.TrimSpace(config.Key)
		issuer := strings.TrimSpace(config.Issuer)
		clientID := strings.TrimSpace(config.ClientID)
		if !providerKeyPattern.MatchString(key) || clientID == "" {
			return nil, fmt.Errorf("OIDC provider key and client ID are invalid for %q", key)
		}
		parsed, err := url.Parse(issuer)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return nil, fmt.Errorf("OIDC provider %q issuer must be an absolute HTTPS URL without credentials, query or fragment", key)
		}
		if _, exists := registry.providers[key]; exists {
			return nil, fmt.Errorf("duplicate OIDC provider key %q", key)
		}
		if _, exists := issuers[issuer]; exists {
			return nil, fmt.Errorf("duplicate OIDC issuer %q", issuer)
		}
		provider, err := oidc.NewProvider(ctx, issuer)
		if err != nil {
			return nil, fmt.Errorf("discover OIDC provider %q: %w", key, err)
		}
		registry.providers[key] = registeredOIDCProvider{
			issuer: issuer,
			verifier: goOIDCTokenVerifier{verifier: provider.Verifier(&oidc.Config{ClientID: clientID})},
		}
		issuers[issuer] = struct{}{}
	}
	return registry, nil
}

func (r *OIDCProviderRegistry) Verify(ctx context.Context, providerKey, rawIDToken string) (string, *VerifiedIDToken, error) {
	if r == nil {
		return "", nil, ErrInvalidBearerToken
	}
	provider, ok := r.providers[strings.TrimSpace(providerKey)]
	if !ok {
		return "", nil, ErrInvalidBearerToken
	}
	token, err := provider.verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return "", nil, ErrInvalidBearerToken
	}
	return provider.issuer, token, nil
}
