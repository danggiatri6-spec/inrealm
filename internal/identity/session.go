package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

var ErrSessionNotFound = errors.New("session not found")

// SessionStore persists only token digests. Raw bearer tokens are returned once
// at creation and are never stored or logged by this package.
type SessionStore interface {
	Create(ctx context.Context, userID string, expiresAt time.Time) (string, error)
	Resolve(ctx context.Context, rawToken string) (Principal, error)
	Revoke(ctx context.Context, rawToken string) error
}

type SQLSessionStore struct { DB *sql.DB }

func (s SQLSessionStore) Create(ctx context.Context, userID string, expiresAt time.Time) (string, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" || !expiresAt.After(time.Now()) { return "", errors.New("active user ID and future expiry are required") }
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil { return "", fmt.Errorf("generate session token: %w", err) }
	raw := base64.RawURLEncoding.EncodeToString(random)
	digest := sha256.Sum256([]byte(raw))
	var sessionID string
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO user_sessions(user_id, token_hash, expires_at)
		SELECT id, $2, $3 FROM users WHERE id = $1 AND status = 'active'
		RETURNING id::text
	`, userID, digest[:], expiresAt.UTC()).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) { return "", ErrIdentityInactive }
	if err != nil { return "", fmt.Errorf("create session: %w", err) }
	return raw, nil
}

func (s SQLSessionStore) Resolve(ctx context.Context, rawToken string) (Principal, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" || len(rawToken) > 128 { return Principal{}, ErrSessionNotFound }
	digest := sha256.Sum256([]byte(rawToken))
	var userID string
	err := s.DB.QueryRowContext(ctx, `
		SELECT s.user_id::text
		FROM user_sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL
		  AND s.expires_at > now() AND u.status = 'active'
	`, digest[:]).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) { return Principal{}, ErrSessionNotFound }
	if err != nil { return Principal{}, fmt.Errorf("resolve session: %w", err) }
	return Principal{UserID:userID}, nil
}

func (s SQLSessionStore) Revoke(ctx context.Context, rawToken string) error {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" || len(rawToken) > 128 { return ErrSessionNotFound }
	digest := sha256.Sum256([]byte(rawToken))
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return fmt.Errorf("begin session revocation: %w", err) }
	defer tx.Rollback()
	var sessionID string
	if err := tx.QueryRowContext(ctx, `SELECT id::text FROM user_sessions WHERE token_hash=$1 AND revoked_at IS NULL`, digest[:]).Scan(&sessionID); err != nil {
		if errors.Is(err, sql.ErrNoRows) { return ErrSessionNotFound }
		return fmt.Errorf("find session to revoke: %w", err)
	}
	// Match refresh rotation's lock order (refresh-token rows before session row)
	// to avoid a logout/refresh deadlock.
	if _, err := tx.ExecContext(ctx, `UPDATE session_refresh_tokens SET revoked_at=COALESCE(revoked_at,now()) WHERE session_id=$1::uuid`, sessionID); err != nil {
		return fmt.Errorf("revoke session refresh tokens: %w", err)
	}
	result, err := tx.ExecContext(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE id=$1::uuid AND revoked_at IS NULL`, sessionID)
	if err != nil { return fmt.Errorf("revoke session: %w", err) }
	rows, err := result.RowsAffected()
	if err != nil { return fmt.Errorf("check revoked session: %w", err) }
	if rows == 0 { return ErrSessionNotFound }
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit session revocation: %w", err) }
	return nil
}

type SessionResolver struct { Store SessionStore }

func (r SessionResolver) Resolve(req *http.Request) (Principal, error) {
	if r.Store == nil { return Principal{}, ErrUnauthenticated }
	parts := strings.Fields(req.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return Principal{}, ErrUnauthenticated
	}
	return r.Store.Resolve(req.Context(), parts[1])
}
