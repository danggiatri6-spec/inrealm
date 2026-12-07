package identity

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestOAuthStateCipherRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	cipher, err := NewOAuthStateCipher(key)
	if err != nil { t.Fatal(err) }
	plaintext := "a-long-pkce-verifier-that-must-not-be-stored-in-plaintext"
	envelope, err := cipher.Encrypt(plaintext)
	if err != nil { t.Fatal(err) }
	if bytes.Contains(envelope, []byte(plaintext)) { t.Fatal("encrypted envelope contains plaintext") }
	got, err := cipher.Decrypt(envelope)
	if err != nil { t.Fatal(err) }
	if got != plaintext { t.Fatalf("decrypted value mismatch: %q", got) }
}

func TestOAuthStateCipherRejectsTamperingAndWrongKey(t *testing.T) {
	key := bytes.Repeat([]byte{0x11}, 32)
	cipher, err := NewOAuthStateCipher(key)
	if err != nil { t.Fatal(err) }
	envelope, err := cipher.Encrypt("pkce-verifier")
	if err != nil { t.Fatal(err) }
	tampered := append([]byte(nil), envelope...)
	tampered[len(tampered)-1] ^= 0x80
	if _, err := cipher.Decrypt(tampered); err == nil { t.Fatal("tampered ciphertext must be rejected") }
	wrong, err := NewOAuthStateCipher(bytes.Repeat([]byte{0x22}, 32))
	if err != nil { t.Fatal(err) }
	if _, err := wrong.Decrypt(envelope); err == nil { t.Fatal("wrong key must be rejected") }
}

func TestOAuthStateCipherRequiresBase64Encoded32ByteKey(t *testing.T) {
	if _, err := NewOAuthStateCipherFromBase64(""); err == nil { t.Fatal("empty key must be rejected") }
	if _, err := NewOAuthStateCipherFromBase64(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil { t.Fatal("short key must be rejected") }
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x7f}, 32))
	if _, err := NewOAuthStateCipherFromBase64(key); err != nil { t.Fatalf("valid key rejected: %v", err) }
}
