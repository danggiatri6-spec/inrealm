package identity

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

const oauthPKCECipherVersion byte = 1

var oauthPKCEAssociatedData = []byte("inrealm/oauth-pkce-verifier/v1")

// OAuthStateCipher encrypts short-lived OAuth transaction secrets at rest.
// The key must be exactly 32 bytes and is supplied independently of the database.
type OAuthStateCipher struct {
	aead cipher.AEAD
}

func NewOAuthStateCipher(key []byte) (*OAuthStateCipher, error) {
	if len(key) != 32 {
		return nil, errors.New("OAuth state encryption key must be exactly 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("initialize OAuth state encryption: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("initialize OAuth state encryption: %w", err)
	}
	return &OAuthStateCipher{aead: aead}, nil
}

// NewOAuthStateCipherFromBase64 accepts standard or raw standard base64.
func NewOAuthStateCipherFromBase64(encoded string) (*OAuthStateCipher, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return nil, errors.New("OAuth state encryption key is required")
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		key, err = base64.RawStdEncoding.DecodeString(encoded)
	}
	if err != nil {
		return nil, errors.New("OAuth state encryption key must be base64-encoded 32-byte key material")
	}
	return NewOAuthStateCipher(key)
}

// Encrypt returns a versioned nonce+ciphertext envelope. Plaintext is never
// included in the persisted representation.
func (c *OAuthStateCipher) Encrypt(plaintext string) ([]byte, error) {
	if c == nil || c.aead == nil || plaintext == "" {
		return nil, errors.New("OAuth state cipher and plaintext are required")
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate OAuth state encryption nonce: %w", err)
	}
	sealed := c.aead.Seal(nil, nonce, []byte(plaintext), oauthPKCEAssociatedData)
	out := make([]byte, 1, 1+len(nonce)+len(sealed))
	out[0] = oauthPKCECipherVersion
	out = append(out, nonce...)
	out = append(out, sealed...)
	return out, nil
}

func (c *OAuthStateCipher) Decrypt(envelope []byte) (string, error) {
	if c == nil || c.aead == nil {
		return "", errors.New("OAuth state cipher is unavailable")
	}
	minimum := 1 + c.aead.NonceSize() + c.aead.Overhead()
	if len(envelope) < minimum || envelope[0] != oauthPKCECipherVersion {
		return "", errors.New("invalid encrypted OAuth state value")
	}
	nonce := envelope[1 : 1+c.aead.NonceSize()]
	ciphertext := envelope[1+c.aead.NonceSize():]
	plaintext, err := c.aead.Open(nil, nonce, ciphertext, oauthPKCEAssociatedData)
	if err != nil {
		return "", errors.New("cannot decrypt OAuth state value")
	}
	return string(plaintext), nil
}
