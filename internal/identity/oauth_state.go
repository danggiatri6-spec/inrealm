package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrOAuthStateNotFound = errors.New("OAuth login state not found")

type OAuthLoginState struct {
	ProviderKey string
	NonceHash []byte
	PKCEVerifier string
	ExpiresAt time.Time
	DeviceAuthorizationID string
}

type OAuthLoginStateStore interface {
	Create(ctx context.Context, state string, login OAuthLoginState) error
	Consume(ctx context.Context, state string) (OAuthLoginState, error)
}

type SQLOAuthLoginStateStore struct { DB *sql.DB; Cipher *OAuthStateCipher }

func GenerateOAuthRandomValue(size int) (string, error) {
	if size < 32 || size > 128 { return "", errors.New("OAuth random value size must be between 32 and 128 bytes") }
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil { return "", fmt.Errorf("generate OAuth random value: %w", err) }
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func OAuthValueHash(value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return sum[:]
}

func (s SQLOAuthLoginStateStore) Create(ctx context.Context, rawState string, login OAuthLoginState) error {
	rawState = strings.TrimSpace(rawState)
	if rawState == "" || strings.TrimSpace(login.ProviderKey) == "" || len(login.NonceHash) != 32 ||
		strings.TrimSpace(login.PKCEVerifier) == "" || !login.ExpiresAt.After(time.Now()) || s.Cipher == nil {
		return errors.New("valid state, provider, nonce hash, PKCE verifier and future expiry are required")
	}
	encryptedVerifier, err := s.Cipher.Encrypt(login.PKCEVerifier)
	if err != nil { return fmt.Errorf("encrypt OAuth PKCE verifier: %w", err) }
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM oauth_login_states WHERE expires_at <= now()`); err != nil {
		return fmt.Errorf("prune expired OAuth login states: %w", err)
	}
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO oauth_login_states(state_hash, provider_key, nonce_hash, pkce_verifier_encrypted, expires_at, device_authorization_id)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, '')::uuid)
	`, OAuthValueHash(rawState), login.ProviderKey, login.NonceHash, encryptedVerifier, login.ExpiresAt.UTC(), login.DeviceAuthorizationID)
	if err != nil { return fmt.Errorf("create OAuth login state: %w", err) }
	return nil
}

func (s SQLOAuthLoginStateStore) Consume(ctx context.Context, rawState string) (OAuthLoginState, error) {
	rawState = strings.TrimSpace(rawState)
	if rawState == "" || len(rawState) > 256 { return OAuthLoginState{}, ErrOAuthStateNotFound }
	if s.Cipher == nil { return OAuthLoginState{}, errors.New("OAuth state cipher is unavailable") }
	var login OAuthLoginState
	var encryptedVerifier []byte
	var deviceAuthorizationID sql.NullString
	err := s.DB.QueryRowContext(ctx, `
		DELETE FROM oauth_login_states
		WHERE state_hash = $1 AND expires_at > now()
		RETURNING provider_key, nonce_hash, pkce_verifier_encrypted, expires_at, device_authorization_id
	`, OAuthValueHash(rawState)).Scan(&login.ProviderKey, &login.NonceHash, &encryptedVerifier, &login.ExpiresAt, &deviceAuthorizationID)
	if errors.Is(err, sql.ErrNoRows) { return OAuthLoginState{}, ErrOAuthStateNotFound }
	if err != nil { return OAuthLoginState{}, fmt.Errorf("consume OAuth login state: %w", err) }
	if deviceAuthorizationID.Valid { login.DeviceAuthorizationID = deviceAuthorizationID.String }
	login.PKCEVerifier, err = s.Cipher.Decrypt(encryptedVerifier)
	if err != nil { return OAuthLoginState{}, fmt.Errorf("decrypt OAuth PKCE verifier: %w", err) }
	return login, nil
}
