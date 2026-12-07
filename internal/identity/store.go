package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrIdentityNotFound = errors.New("external identity not found")
	ErrIdentityConflict = errors.New("external identity or email already linked")
	ErrUnverifiedEmail  = errors.New("verified email is required for account creation")
	ErrIdentityInactive = errors.New("identity belongs to an inactive user")
)

type ExternalIdentity struct {
	Provider       string
	Subject        string
	Email          string
	EmailVerified  bool
	DisplayName    string
}

type IdentityStore interface {
	FindUserID(ctx context.Context, provider, subject string) (string, error)
	CreateUser(ctx context.Context, identity ExternalIdentity) (string, error)
	Link(ctx context.Context, userID string, identity ExternalIdentity) error
}

type SQLIdentityStore struct {
	DB *sql.DB
}

func (s SQLIdentityStore) FindUserID(ctx context.Context, provider, subject string) (string, error) {
	var userID, status string
	err := s.DB.QueryRowContext(ctx, `
		SELECT ei.user_id::text, u.status
		FROM external_identities ei
		JOIN users u ON u.id = ei.user_id
		WHERE ei.provider = $1 AND ei.provider_subject = $2
	`, strings.TrimSpace(provider), strings.TrimSpace(subject)).Scan(&userID, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrIdentityNotFound
	}
	if err != nil {
		return "", fmt.Errorf("find external identity: %w", err)
	}
	if status != "active" {
		return "", ErrIdentityInactive
	}
	return userID, nil
}

func (s SQLIdentityStore) CreateUser(ctx context.Context, external ExternalIdentity) (string, error) {
	if !external.EmailVerified || strings.TrimSpace(external.Email) == "" {
		return "", ErrUnverifiedEmail
	}
	provider, subject := strings.TrimSpace(external.Provider), strings.TrimSpace(external.Subject)
	email, displayName := strings.TrimSpace(external.Email), strings.TrimSpace(external.DisplayName)
	if provider == "" || subject == "" || displayName == "" {
		return "", errors.New("provider, subject and display name are required")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return "", fmt.Errorf("begin identity registration: %w", err) }
	defer tx.Rollback()

	var userID string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO users(email, display_name)
		VALUES ($1, $2)
		RETURNING id::text
	`, email, displayName).Scan(&userID)
	if err != nil { return "", classifyIdentityError(err) }

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO external_identities(user_id, provider, provider_subject, email, email_verified)
		VALUES ($1, $2, $3, $4, TRUE)
	`, userID, provider, subject, email); err != nil {
		return "", classifyIdentityError(err)
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit identity registration: %w", err)
	}
	return userID, nil
}

// Link attaches an identity only to the already-authenticated user supplied by
// the caller. It deliberately does not search by email or merge accounts.
func (s SQLIdentityStore) Link(ctx context.Context, userID string, external ExternalIdentity) error {
	userID = strings.TrimSpace(userID)
	provider, subject := strings.TrimSpace(external.Provider), strings.TrimSpace(external.Subject)
	if userID == "" || provider == "" || subject == "" {
		return errors.New("user ID, provider and subject are required")
	}

	// Lock the target user while linking. This prevents a concurrent suspension
	// from racing the active-account check and ensures identities cannot be
	// attached to disabled accounts.
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin identity link: %w", err)
	}
	defer tx.Rollback()

	var status string
	err = tx.QueryRowContext(ctx, `
		SELECT status FROM users WHERE id = $1 FOR UPDATE
	`, userID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrIdentityNotFound
	}
	if err != nil {
		return fmt.Errorf("check identity link target: %w", err)
	}
	if status != "active" {
		return ErrIdentityInactive
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO external_identities(user_id, provider, provider_subject, email, email_verified)
		VALUES ($1, $2, $3, NULLIF($4, ''), $5)
	`, userID, provider, subject, strings.TrimSpace(external.Email), external.EmailVerified)
	if err != nil {
		return classifyIdentityError(err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit identity link: %w", err)
	}
	return nil
}

func classifyIdentityError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrIdentityConflict
		case "23503":
			return ErrIdentityNotFound
		}
	}
	return err
}
