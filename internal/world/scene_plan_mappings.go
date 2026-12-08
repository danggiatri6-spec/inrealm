package world

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// lockSceneEntitlementWorld serializes every mapping mutation and subscription
// entitlement reconciliation for a world. A world-scoped lock (rather than a
// plan-scoped lock) also covers subscriptions that change plan codes.
func lockSceneEntitlementWorld(ctx context.Context, tx *sql.Tx, worldID string) error {
	var acquired int
	if err := tx.QueryRowContext(ctx,
		"SELECT 1 FROM (SELECT pg_advisory_xact_lock(hashtext('inrealm-scene-entitlements'), hashtext($1))) AS world_lock",
		worldID).Scan(&acquired); err != nil {
		return fmt.Errorf("lock world scene entitlements: %w", err)
	}
	return nil
}

// SetWorldPlanScenePackages replaces the complete server-controlled package
// allowlist for one plan. It is an owner-only configuration operation; callers
// must never expose plan/package assignment to ordinary subscribers.
func (s SQLStore) SetWorldPlanScenePackages(ctx context.Context, ownerID, worldID, planCode string, packageIDs []string) error {
	planCode = strings.TrimSpace(planCode)
	if !sceneIDPattern.MatchString(planCode) || len(planCode) > 64 {
		return fmt.Errorf("%w: invalid plan code", ErrInvalidSceneEntitlement)
	}
	if len(packageIDs) > 500 {
		return fmt.Errorf("%w: too many scene packages in plan", ErrInvalidSceneEntitlement)
	}
	seen := make(map[string]struct{}, len(packageIDs))
	for _, id := range packageIDs {
		if !uuidPattern.MatchString(id) {
			return fmt.Errorf("%w: package IDs must be UUIDs", ErrInvalidSceneEntitlement)
		}
		if _, ok := seen[id]; ok {
			return fmt.Errorf("%w: duplicate package ID", ErrInvalidSceneEntitlement)
		}
		seen[id] = struct{}{}
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return fmt.Errorf("begin plan mapping transaction: %w", err) }
	defer tx.Rollback()

	if err := lockSceneEntitlementWorld(ctx, tx, worldID); err != nil {
		return err
	}

	var owner bool
	if err := tx.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM worlds WHERE id=$1 AND owner_user_id=$2 AND lifecycle_state <> 'archived')",
		worldID, ownerID).Scan(&owner); err != nil {
		return fmt.Errorf("check plan mapping owner: %w", err)
	}
	if !owner { return ErrSceneEntitlementForbidden }

	for _, packageID := range packageIDs {
		var valid bool
		if err := tx.QueryRowContext(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM world_scene_packages
				WHERE world_id=$1 AND id=$2 AND status='published' AND access_policy='entitlement'
			)
		`, worldID, packageID).Scan(&valid); err != nil {
			return fmt.Errorf("validate plan scene package: %w", err)
		}
		if !valid {
			return fmt.Errorf("%w: every package must be published, entitlement-gated and belong to this world", ErrInvalidSceneEntitlement)
		}
	}

	if _, err := tx.ExecContext(ctx,
		"DELETE FROM world_plan_scene_packages WHERE world_id=$1 AND plan_code=$2", worldID, planCode); err != nil {
		return fmt.Errorf("replace plan package mapping: %w", err)
	}
	for _, packageID := range packageIDs {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO world_plan_scene_packages(world_id, plan_code, scene_package_id) VALUES($1,$2,$3)",
			worldID, planCode, packageID); err != nil {
			return fmt.Errorf("insert plan package mapping: %w", err)
		}
	}

	// Reconcile existing subscriptions atomically with the new mapping.
	if _, err := tx.ExecContext(ctx, `
		UPDATE world_scene_entitlements e
		SET revoked_at=now()
		FROM world_subscriptions sub
		WHERE e.subscription_id=sub.id AND sub.world_id=$1 AND sub.plan_code=$2
		  AND e.source_type='subscription' AND e.revoked_at IS NULL
		  AND NOT EXISTS (
			  SELECT 1 FROM world_plan_scene_packages m
			  WHERE m.world_id=sub.world_id AND m.plan_code=sub.plan_code
				AND m.scene_package_id=e.scene_package_id
		  )
	`, worldID, planCode); err != nil {
		return fmt.Errorf("revoke removed plan package grants: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO world_scene_entitlements
			(user_id, scene_package_id, source_type, source_reference, subscription_id, starts_at, expires_at)
		SELECT sub.user_id, m.scene_package_id, 'subscription', sub.id::text, sub.id,
			   sub.current_period_start, NULL
		FROM world_subscriptions sub
		JOIN world_plan_scene_packages m ON m.world_id=sub.world_id AND m.plan_code=sub.plan_code
		JOIN world_scene_packages p ON p.id=m.scene_package_id AND p.status='published'
		JOIN worlds w ON w.id=sub.world_id AND w.lifecycle_state='active'
		WHERE sub.world_id=$1 AND sub.plan_code=$2
		  AND sub.status IN ('active','trialing')
		  AND sub.current_period_start <= now() AND sub.current_period_end > now()
		ON CONFLICT (user_id, scene_package_id, source_type, source_reference)
		DO UPDATE SET subscription_id=EXCLUDED.subscription_id,
					  starts_at=EXCLUDED.starts_at, expires_at=NULL, revoked_at=NULL
	`, worldID, planCode); err != nil {
		return fmt.Errorf("grant mapped plan packages: %w", err)
	}
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit plan package mapping: %w", err) }
	return nil
}

// GrantMappedSubscriptionScenePackages applies the configured plan mapping to
// one verified subscription. A missing mapping is a valid empty plan, not an
// authorization bypass. The subscription must be active/trialing and in-period.
func (s SQLStore) GrantMappedSubscriptionScenePackages(ctx context.Context, subscriptionID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return fmt.Errorf("begin subscription package grant: %w", err) }
	defer tx.Rollback()

	var worldID string
	if err := tx.QueryRowContext(ctx,
		"SELECT world_id::text FROM world_subscriptions WHERE id=$1", subscriptionID).Scan(&worldID); err != nil {
		if err == sql.ErrNoRows {
			return ErrSubscriptionUnavailable
		}
		return fmt.Errorf("load subscription world for entitlement lock: %w", err)
	}
	if err := lockSceneEntitlementWorld(ctx, tx, worldID); err != nil {
		return err
	}

	var eligible bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM world_subscriptions
			WHERE id=$1 AND status IN ('active','trialing')
			  AND current_period_start <= now() AND current_period_end > now()
		)
	`, subscriptionID).Scan(&eligible); err != nil {
		return fmt.Errorf("check subscription eligibility: %w", err)
	}
	if !eligible { return ErrSubscriptionUnavailable }

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO world_scene_entitlements
			(user_id, scene_package_id, source_type, source_reference, subscription_id, starts_at, expires_at)
		SELECT sub.user_id, m.scene_package_id, 'subscription', sub.id::text, sub.id,
			   sub.current_period_start, NULL
		FROM world_subscriptions sub
		JOIN world_plan_scene_packages m ON m.world_id=sub.world_id AND m.plan_code=sub.plan_code
		JOIN world_scene_packages p ON p.id=m.scene_package_id AND p.status='published'
		JOIN worlds w ON w.id=sub.world_id AND w.lifecycle_state='active'
		WHERE sub.id=$1 AND sub.status IN ('active','trialing')
		  AND sub.current_period_start <= now() AND sub.current_period_end > now()
		ON CONFLICT (user_id, scene_package_id, source_type, source_reference)
		DO UPDATE SET subscription_id=EXCLUDED.subscription_id,
					  starts_at=EXCLUDED.starts_at, expires_at=NULL, revoked_at=NULL
	`, subscriptionID); err != nil {
		return fmt.Errorf("grant mapped subscription packages: %w", err)
	}

	// Remove stale grants if a plan was downgraded or its mapping changed.
	if _, err := tx.ExecContext(ctx, `
		UPDATE world_scene_entitlements e
		SET revoked_at=now()
		FROM world_subscriptions sub
		WHERE sub.id=$1 AND e.subscription_id=sub.id
		  AND e.source_type='subscription' AND e.revoked_at IS NULL
		  AND NOT EXISTS (
			  SELECT 1 FROM world_plan_scene_packages m
			  WHERE m.world_id=sub.world_id AND m.plan_code=sub.plan_code
				AND m.scene_package_id=e.scene_package_id
		  )
	`, subscriptionID); err != nil {
		return fmt.Errorf("revoke stale subscription packages: %w", err)
	}
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit subscription package grants: %w", err) }
	return nil
}

