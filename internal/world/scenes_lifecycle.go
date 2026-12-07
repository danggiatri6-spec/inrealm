package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SetScenePackageStatus allows only the owning account to disable or republish
// an immutable scene version. It never changes package metadata or its digest.
func (s SQLStore) SetScenePackageStatus(ctx context.Context, ownerID, worldID, packageID, status string) error {
	if status != "published" && status != "disabled" {
		return errors.New("status must be published or disabled")
	}
	result, err := s.DB.ExecContext(ctx, `
		UPDATE world_scene_packages p
		SET status = $4, updated_at = now()
		FROM worlds w
		WHERE p.id = $1 AND p.world_id = $2 AND w.id = p.world_id
		  AND w.owner_user_id = $3
	`, packageID, worldID, ownerID, status)
	if err != nil {
		return fmt.Errorf("set scene package status: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read scene package update result: %w", err)
	}
	if affected == 1 {
		return nil
	}

	var packageExists bool
	if err := s.DB.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM world_scene_packages WHERE id = $1 AND world_id = $2)",
		packageID, worldID).Scan(&packageExists); err != nil {
		return fmt.Errorf("check scene package existence: %w", err)
	}
	if !packageExists {
		return ErrNotFound
	}
	var owner bool
	if err := s.DB.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM worlds WHERE id = $1 AND owner_user_id = $2)",
		worldID, ownerID).Scan(&owner); err != nil {
		return fmt.Errorf("check scene package owner: %w", err)
	}
	if !owner {
		return ErrScenePackageForbidden
	}
	return ErrNotFound
}

var _ = sql.ErrNoRows
