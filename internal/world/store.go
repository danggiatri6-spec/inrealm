package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrNotFound  = errors.New("world not found")
	ErrForbidden = errors.New("world access denied")
	ErrConflict  = errors.New("world already exists")
)

type Store interface {
	Create(ctx context.Context, ownerID string, input CreateInput) (World, error)
	Get(ctx context.Context, userID, worldID string) (World, error)
	List(ctx context.Context, userID string) ([]World, error)
	Update(ctx context.Context, userID, worldID string, input UpdateInput) (World, error)
}

type SQLStore struct {
	DB *sql.DB
}

func classifyWriteError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrConflict
		case "23503":
			return ErrForbidden
		}
	}
	return err
}

func (s SQLStore) Create(ctx context.Context, ownerID string, in CreateInput) (World, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return World{}, fmt.Errorf("begin world creation: %w", err)
	}
	defer tx.Rollback()

	var w World
	err = tx.QueryRowContext(ctx, `
		INSERT INTO worlds (slug, name, description, world_type, owner_user_id, template_key)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''))
		RETURNING id::text, slug, name, description, world_type, lifecycle_state,
		          owner_user_id::text, template_key, created_at, updated_at
	`, in.Slug, in.Name, in.Description, in.Type, ownerID, in.TemplateKey).Scan(
		&w.ID, &w.Slug, &w.Name, &w.Description, &w.Type, &w.State,
		&w.OwnerUserID, &w.TemplateKey, &w.CreatedAt, &w.UpdatedAt,
	)
	if err != nil {
		return World{}, fmt.Errorf("insert world: %w", classifyWriteError(err))
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO world_memberships (world_id, user_id, membership_role)
		VALUES ($1, $2, 'owner')
	`, w.ID, ownerID); err != nil {
		return World{}, fmt.Errorf("create owner membership: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return World{}, fmt.Errorf("commit world creation: %w", err)
	}
	return w, nil
}

func (s SQLStore) Get(ctx context.Context, userID, worldID string) (World, error) {
	var w World
	err := s.DB.QueryRowContext(ctx, `
		SELECT w.id::text, w.slug, w.name, w.description, w.world_type,
		       w.lifecycle_state, w.owner_user_id::text, w.template_key,
		       w.created_at, w.updated_at
		FROM worlds w
		WHERE w.id = $1 AND (
			w.owner_user_id = $2 OR
			EXISTS (SELECT 1 FROM world_memberships m WHERE m.world_id = w.id AND m.user_id = $2) OR
			(w.world_type = 'public' AND w.lifecycle_state = 'active')
		)
	`, worldID, userID).Scan(&w.ID, &w.Slug, &w.Name, &w.Description, &w.Type,
		&w.State, &w.OwnerUserID, &w.TemplateKey, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return World{}, ErrNotFound
	}
	if err != nil {
		return World{}, fmt.Errorf("get world: %w", err)
	}
	return w, nil
}

func (s SQLStore) List(ctx context.Context, userID string) ([]World, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT DISTINCT w.id::text, w.slug, w.name, w.description, w.world_type,
		       w.lifecycle_state, w.owner_user_id::text, w.template_key,
		       w.created_at, w.updated_at
		FROM worlds w
		LEFT JOIN world_memberships m ON m.world_id = w.id AND m.user_id = $1
		WHERE w.owner_user_id = $1 OR m.user_id = $1 OR
		      (w.world_type = 'public' AND w.lifecycle_state = 'active')
		ORDER BY w.created_at DESC
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("list worlds: %w", err)
	}
	defer rows.Close()

	result := make([]World, 0)
	for rows.Next() {
		var w World
		if err := rows.Scan(&w.ID, &w.Slug, &w.Name, &w.Description, &w.Type,
			&w.State, &w.OwnerUserID, &w.TemplateKey, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan world: %w", err)
		}
		result = append(result, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate worlds: %w", err)
	}
	return result, nil
}

func (s SQLStore) Update(ctx context.Context, userID, worldID string, in UpdateInput) (World, error) {
	var w World
	err := s.DB.QueryRowContext(ctx, `
		UPDATE worlds SET
			name = COALESCE($3, name),
			description = COALESCE($4, description),
			lifecycle_state = COALESCE($5, lifecycle_state),
			updated_at = now()
		WHERE id = $1 AND owner_user_id = $2
		RETURNING id::text, slug, name, description, world_type, lifecycle_state,
		          owner_user_id::text, template_key, created_at, updated_at
	`, worldID, userID, in.Name, in.Description, in.State).Scan(
		&w.ID, &w.Slug, &w.Name, &w.Description, &w.Type, &w.State,
		&w.OwnerUserID, &w.TemplateKey, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if checkErr := s.DB.QueryRowContext(ctx,
			"SELECT EXISTS(SELECT 1 FROM worlds WHERE id = $1)", worldID).Scan(&exists); checkErr != nil {
			return World{}, fmt.Errorf("check world existence: %w", checkErr)
		}
		if exists {
			return World{}, ErrForbidden
		}
		return World{}, ErrNotFound
	}
	if err != nil {
		return World{}, fmt.Errorf("update world: %w", err)
	}
	return w, nil
}
