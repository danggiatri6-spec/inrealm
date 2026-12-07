package identity

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// OIDCProviderConfig is an explicit server-side allowlist entry. Clients may
// select only Key; they can never supply an issuer URL or client ID.
type OIDCProviderConfig struct {
	Key string `json:"key"`
	Issuer string `json:"issuer"`
	ClientID string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	RedirectURL string `json:"redirect_url,omitempty"`
}

type registeredOIDCProvider struct {
	issuer string
	verifier IDTokenVerifier
	oauth *oauth2.Config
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
		if (strings.TrimSpace(config.ClientSecret) == "") != (strings.TrimSpace(config.RedirectURL) == "") {
			return nil, fmt.Errorf("OIDC provider %q must configure both client_secret and redirect_url for authorization-code login", key)
		}
		registered := registeredOIDCProvider{
			issuer: issuer,
			verifier: goOIDCTokenVerifier{verifier: provider.Verifier(&oidc.Config{ClientID: clientID})},
		}
		if strings.TrimSpace(config.ClientSecret) != "" {
			redirect, parseErr := url.Parse(strings.TrimSpace(config.RedirectURL))
			if parseErr != nil || redirect.Scheme != "https" || redirect.Host == "" || redirect.User != nil || redirect.Fragment != "" {
				return nil, fmt.Errorf("OIDC provider %q redirect_url must be an absolute HTTPS URL without credentials or fragment", key)
			}
			registered.oauth = &oauth2.Config{
				ClientID: clientID,
				ClientSecret: strings.TrimSpace(config.ClientSecret),
				Endpoint: provider.Endpoint(),
				RedirectURL: redirect.String(),
				Scopes: []string{oidc.ScopeOpenID, "email", "profile"},
			}
		}
		registry.providers[key] = registered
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

func (r *OIDCProviderRegistry) AuthorizationURL(providerKey, state, nonce, pkceVerifier string) (string, error) {
	if r == nil { return "", ErrInvalidBearerToken }
	provider, ok := r.providers[strings.TrimSpace(providerKey)]
	if !ok || provider.oauth == nil { return "", ErrInvalidBearerToken }
	return provider.oauth.AuthCodeURL(state,
		oauth2.SetAuthURLParam("nonce", nonce),
		oauth2.S256ChallengeOption(pkceVerifier),
	), nil
}

func (r *OIDCProviderRegistry) ExchangeAuthorizationCodeWithIssuer(ctx context.Context, providerKey, code, pkceVerifier string) (string, *VerifiedIDToken, error) {
	if r == nil { return "", nil, ErrInvalidBearerToken }
	provider, ok := r.providers[strings.TrimSpace(providerKey)]
	if !ok || provider.oauth == nil { return "", nil, ErrInvalidBearerToken }
	token, err := provider.oauth.Exchange(ctx, code, oauth2.VerifierOption(pkceVerifier))
	if err != nil { return "", nil, ErrInvalidBearerToken }
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || strings.TrimSpace(rawIDToken) == "" { return "", nil, ErrInvalidBearerToken }
	verified, err := provider.verifier.Verify(ctx, rawIDToken)
	if err != nil { return "", nil, ErrInvalidBearerToken }
	return provider.issuer, verified, nil
}
