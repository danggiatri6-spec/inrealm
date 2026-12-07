package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var ErrSceneEntitlementForbidden = errors.New("only the world owner can manage scene entitlements")

type ScenePackageAccess struct {
	Allowed   bool       `json:"allowed"`
	Reason    string     `json:"reason"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type SceneEntitlement struct {
	ID             string     `json:"id"`
	UserID         string     `json:"user_id"`
	ScenePackageID string     `json:"scene_package_id"`
	SourceType     string     `json:"source_type"`
	StartsAt       time.Time  `json:"starts_at"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
}

type ScenePackageEntitlementStore interface {
	GetScenePackageAccess(ctx context.Context, userID, worldID, packageID string) (ScenePackageAccess, error)
	GrantScenePackageAccess(ctx context.Context, ownerID, worldID, packageID, userID string, expiresAt *time.Time) (SceneEntitlement, error)
	RevokeScenePackageAccess(ctx context.Context, ownerID, worldID, packageID, userID string) error
}

// GetScenePackageAccess checks current package publication and world lifecycle
// before considering an owner bypass or a live entitlement grant.
func (s SQLStore) GetScenePackageAccess(ctx context.Context, userID, worldID, packageID string) (ScenePackageAccess, error) {
	var ownerID string
	var published bool
	err := s.DB.QueryRowContext(ctx, `
		SELECT w.owner_user_id::text, (p.status = 'published' AND w.lifecycle_state = 'active')
		FROM world_scene_packages p
		JOIN worlds w ON w.id = p.world_id
		WHERE p.id = $1 AND p.world_id = $2
	`, packageID, worldID).Scan(&ownerID, &published)
	if errors.Is(err, sql.ErrNoRows) {
		return ScenePackageAccess{}, ErrNotFound
	}
	if err != nil {
		return ScenePackageAccess{}, fmt.Errorf("load scene package access context: %w", err)
	}
	if !published {
		return ScenePackageAccess{}, ErrNotFound
	}
	if ownerID == userID {
		return ScenePackageAccess{Allowed: true, Reason: "world_owner"}, nil
	}

	var expiresAt sql.NullTime
	err = s.DB.QueryRowContext(ctx, `
		SELECT CASE
			WHEN e.expires_at IS NULL THEN
				CASE WHEN e.source_type = 'subscription' THEN sub.current_period_end ELSE NULL END
			WHEN e.source_type = 'subscription' AND sub.current_period_end < e.expires_at THEN sub.current_period_end
			ELSE e.expires_at
		END
		FROM world_scene_entitlements e
		LEFT JOIN world_subscriptions sub ON sub.id = e.subscription_id
		WHERE e.user_id = $1 AND e.scene_package_id = $2
		  AND e.revoked_at IS NULL
		  AND e.starts_at <= now()
		  AND (e.expires_at IS NULL OR e.expires_at > now())
		  AND (
			e.source_type <> 'subscription'
			OR (sub.id IS NOT NULL AND sub.status IN ('active', 'trialing')
				AND sub.current_period_start <= now() AND sub.current_period_end > now())
		  )
		ORDER BY CASE WHEN e.expires_at IS NULL THEN sub.current_period_end ELSE e.expires_at END DESC NULLS FIRST
		LIMIT 1
	`, userID, packageID).Scan(&expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ScenePackageAccess{Allowed: false, Reason: "entitlement_required"}, nil
	}
	if err != nil {
		return ScenePackageAccess{}, fmt.Errorf("check scene package entitlement: %w", err)
	}
	decision := ScenePackageAccess{Allowed: true, Reason: "entitled"}
	if expiresAt.Valid {
		decision.ExpiresAt = &expiresAt.Time
	}
	return decision, nil
}

// GrantScenePackageAccess creates or renews a world-owner-issued grant. Billing
// integrations must use verified provider events and subscription-backed grants.
func (s SQLStore) GrantScenePackageAccess(ctx context.Context, ownerID, worldID, packageID, userID string, expiresAt *time.Time) (SceneEntitlement, error) {
	if expiresAt != nil && !expiresAt.After(time.Now()) {
		return SceneEntitlement{}, errors.New("expires_at must be in the future")
	}
	const sourceReference = "owner-grant"
	var item SceneEntitlement
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO world_scene_entitlements
			(user_id, scene_package_id, source_type, source_reference, starts_at, expires_at, granted_by)
		SELECT target.id, p.id, 'owner_grant', $5, now(), $6, $3
		FROM world_scene_packages p
		JOIN worlds w ON w.id = p.world_id
		JOIN users target ON target.id = $4 AND target.status = 'active'
		WHERE p.id = $1 AND p.world_id = $2 AND p.status = 'published'
		  AND w.lifecycle_state = 'active' AND w.owner_user_id = $3
		ON CONFLICT (user_id, scene_package_id, source_type, source_reference)
		DO UPDATE SET starts_at = now(), expires_at = EXCLUDED.expires_at,
			revoked_at = NULL, granted_by = EXCLUDED.granted_by
		RETURNING id::text, user_id::text, scene_package_id::text, source_type, starts_at, expires_at
	`, packageID, worldID, ownerID, userID, sourceReference, expiresAt).Scan(
		&item.ID, &item.UserID, &item.ScenePackageID, &item.SourceType, &item.StartsAt, &item.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SceneEntitlement{}, s.classifySceneEntitlementTarget(ctx, ownerID, worldID, packageID, userID)
	}
	if err != nil {
		return SceneEntitlement{}, fmt.Errorf("grant scene package access: %w", err)
	}
	return item, nil
}

func (s SQLStore) RevokeScenePackageAccess(ctx context.Context, ownerID, worldID, packageID, userID string) error {
	result, err := s.DB.ExecContext(ctx, `
		UPDATE world_scene_entitlements e
		SET revoked_at = now()
		FROM world_scene_packages p
		JOIN worlds w ON w.id = p.world_id
		WHERE e.scene_package_id = p.id AND p.id = $1 AND p.world_id = $2
		  AND e.user_id = $4 AND e.source_type = 'owner_grant'
		  AND e.revoked_at IS NULL AND w.owner_user_id = $3
	`, packageID, worldID, ownerID, userID)
	if err != nil {
		return fmt.Errorf("revoke scene package access: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read scene entitlement revoke result: %w", err)
	}
	if affected > 0 {
		return nil
	}
	return s.classifySceneEntitlementTarget(ctx, ownerID, worldID, packageID, userID)
}

func (s SQLStore) classifySceneEntitlementTarget(ctx context.Context, ownerID, worldID, packageID, userID string) error {
	var exists, owner, target bool
	if err := s.DB.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM world_scene_packages WHERE id=$1 AND world_id=$2)", packageID, worldID).Scan(&exists); err != nil {
		return fmt.Errorf("check scene package: %w", err)
	}
	if !exists {
		return ErrNotFound
	}
	if err := s.DB.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM worlds WHERE id=$1 AND owner_user_id=$2)", worldID, ownerID).Scan(&owner); err != nil {
		return fmt.Errorf("check world owner: %w", err)
	}
	if !owner {
		return ErrSceneEntitlementForbidden
	}
	if err := s.DB.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND status='active')", userID).Scan(&target); err != nil {
		return fmt.Errorf("check entitlement target: %w", err)
	}
	if !target {
		return ErrNotFound
	}
	return ErrNotFound
}
