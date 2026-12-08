package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrSceneEntitlementForbidden = errors.New("only the world owner can manage scene entitlements")
var ErrInvalidSceneEntitlement = errors.New("invalid scene entitlement")

var ErrSubscriptionIdentityConflict = errors.New("provider subscription is already bound to a different user or world")
var ErrSubscriptionUnavailable = errors.New("subscription or scene package is not eligible for entitlement")

type WorldSubscriptionInput struct {
	UserID string
	WorldID string
	Provider string
	ProviderSubscriptionID string
	PlanCode string
	Status string
	CurrentPeriodStart time.Time
	CurrentPeriodEnd time.Time
	CancelAtPeriodEnd bool
}

type WorldSubscription struct {
	ID string `json:"id"`
	UserID string `json:"user_id"`
	WorldID string `json:"world_id"`
	Provider string `json:"provider"`
	ProviderSubscriptionID string `json:"provider_subscription_id"`
	PlanCode string `json:"plan_code"`
	Status string `json:"status"`
	CurrentPeriodStart time.Time `json:"current_period_start"`
	CurrentPeriodEnd time.Time `json:"current_period_end"`
	CancelAtPeriodEnd bool `json:"cancel_at_period_end"`
}

type WorldSubscriptionStore interface {
	UpsertWorldSubscription(ctx context.Context, in WorldSubscriptionInput) (WorldSubscription, error)
	GrantSubscriptionScenePackage(ctx context.Context, subscriptionID, packageID string) error
}

// UpsertWorldSubscription is an internal persistence boundary for a verified
// billing-provider adapter. Never call it with client-submitted payment state.
func (s SQLStore) UpsertWorldSubscription(ctx context.Context, in WorldSubscriptionInput) (WorldSubscription, error) {
	in.Provider = strings.TrimSpace(in.Provider)
	in.ProviderSubscriptionID = strings.TrimSpace(in.ProviderSubscriptionID)
	in.PlanCode = strings.TrimSpace(in.PlanCode)
	if in.Provider == "" || len(in.Provider) > 40 || in.ProviderSubscriptionID == "" || len(in.ProviderSubscriptionID) > 200 {
		return WorldSubscription{}, errors.New("provider and provider subscription ID are required and must fit their limits")
	}
	if !sceneIDPattern.MatchString(in.PlanCode) || len(in.PlanCode) > 64 {
		return WorldSubscription{}, errors.New("plan code must be lowercase letters, digits, underscore or hyphen (max 64)")
	}
	switch in.Status {
	case "trialing", "active", "past_due", "canceled", "expired":
	default:
		return WorldSubscription{}, errors.New("invalid subscription status")
	}
	if !in.CurrentPeriodEnd.After(in.CurrentPeriodStart) {
		return WorldSubscription{}, errors.New("subscription period end must be after period start")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return WorldSubscription{}, fmt.Errorf("begin verified subscription upsert: %w", err)
	}
	defer tx.Rollback()
	if err := lockSceneEntitlementWorld(ctx, tx, in.WorldID); err != nil {
		return WorldSubscription{}, err
	}

	var item WorldSubscription
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_subscriptions
			(user_id, world_id, provider, provider_subscription_id, plan_code, status,
			 current_period_start, current_period_end, cancel_at_period_end)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (provider, provider_subscription_id) DO UPDATE SET
			plan_code = EXCLUDED.plan_code,
			status = EXCLUDED.status,
			current_period_start = EXCLUDED.current_period_start,
			current_period_end = EXCLUDED.current_period_end,
			cancel_at_period_end = EXCLUDED.cancel_at_period_end,
			updated_at = now()
		WHERE world_subscriptions.user_id = EXCLUDED.user_id
		  AND world_subscriptions.world_id = EXCLUDED.world_id
		RETURNING id::text, user_id::text, world_id::text, provider,
			provider_subscription_id, plan_code, status, current_period_start,
			current_period_end, cancel_at_period_end
	`, in.UserID, in.WorldID, in.Provider, in.ProviderSubscriptionID, in.PlanCode,
		in.Status, in.CurrentPeriodStart, in.CurrentPeriodEnd, in.CancelAtPeriodEnd).Scan(
		&item.ID, &item.UserID, &item.WorldID, &item.Provider, &item.ProviderSubscriptionID,
		&item.PlanCode, &item.Status, &item.CurrentPeriodStart, &item.CurrentPeriodEnd, &item.CancelAtPeriodEnd)
	if errors.Is(err, sql.ErrNoRows) {
		return WorldSubscription{}, ErrSubscriptionIdentityConflict
	}
	if err != nil {
		return WorldSubscription{}, fmt.Errorf("upsert verified world subscription: %w", err)
	}
	// Any billing-state transition invalidates outstanding bearer grants for
	// this user's world. The user may obtain a fresh grant if access remains valid.
	if _, err := tx.ExecContext(ctx, `
		UPDATE scene_download_grants SET revoked_at = now()
		WHERE user_id = $1 AND world_id = $2 AND revoked_at IS NULL
	`, in.UserID, in.WorldID); err != nil {
		return WorldSubscription{}, fmt.Errorf("revoke scene grants after subscription update: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return WorldSubscription{}, fmt.Errorf("commit verified subscription upsert: %w", err)
	}
	return item, nil
}

// GrantSubscriptionScenePackage attaches a published package to an active
// subscription. The subscription's current period end is the effective expiry;
// renewals therefore extend access without requiring a new grant row.
func (s SQLStore) GrantSubscriptionScenePackage(ctx context.Context, subscriptionID, packageID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin subscription scene package grant: %w", err)
	}
	defer tx.Rollback()

	var worldID string
	if err := tx.QueryRowContext(ctx,
		"SELECT world_id::text FROM world_subscriptions WHERE id=$1", subscriptionID).Scan(&worldID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSubscriptionUnavailable
		}
		return fmt.Errorf("load subscription world for entitlement lock: %w", err)
	}
	if err := lockSceneEntitlementWorld(ctx, tx, worldID); err != nil {
		return err
	}

	result, err := tx.ExecContext(ctx, `
		INSERT INTO world_scene_entitlements
			(user_id, scene_package_id, source_type, source_reference, subscription_id, starts_at, expires_at)
		SELECT sub.user_id, p.id, 'subscription', sub.id::text, sub.id,
			sub.current_period_start, NULL
		FROM world_subscriptions sub
		JOIN world_scene_packages p ON p.id = $2 AND p.world_id = sub.world_id
		JOIN world_plan_scene_packages mapping
		  ON mapping.world_id = sub.world_id AND mapping.plan_code = sub.plan_code
		 AND mapping.scene_package_id = p.id
		JOIN worlds w ON w.id = p.world_id
		WHERE sub.id = $1 AND sub.status IN ('active', 'trialing')
		  AND sub.current_period_start <= now() AND sub.current_period_end > now()
		  AND p.status = 'published' AND w.lifecycle_state = 'active'
		ON CONFLICT (user_id, scene_package_id, source_type, source_reference)
		DO UPDATE SET subscription_id = EXCLUDED.subscription_id,
			starts_at = EXCLUDED.starts_at, expires_at = NULL, revoked_at = NULL
	`, subscriptionID, packageID)
	if err != nil {
		return fmt.Errorf("grant subscription scene package: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read subscription entitlement result: %w", err)
	}
	if affected == 0 {
		return ErrSubscriptionUnavailable
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit subscription scene package grant: %w", err)
	}
	return nil
}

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
	var ownerID, accessPolicy string
	var published bool
	err := s.DB.QueryRowContext(ctx, `
		SELECT w.owner_user_id::text, p.access_policy, (p.status = 'published' AND w.lifecycle_state = 'active')
		FROM world_scene_packages p
		JOIN worlds w ON w.id = p.world_id
		WHERE p.id = $1 AND p.world_id = $2
	`, packageID, worldID).Scan(&ownerID, &accessPolicy, &published)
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
	if accessPolicy == "world_access" {
		return ScenePackageAccess{Allowed: true, Reason: "world_access"}, nil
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
			OR (
				sub.id IS NOT NULL
				AND sub.status IN ('active', 'trialing')
				AND sub.current_period_start <= now()
				AND sub.current_period_end > now()
				AND EXISTS (
					SELECT 1
					FROM world_plan_scene_packages mapping
					WHERE mapping.world_id = sub.world_id
					  AND mapping.plan_code = sub.plan_code
					  AND mapping.scene_package_id = e.scene_package_id
				)
			)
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
		return SceneEntitlement{}, fmt.Errorf("%w: expires_at must be in the future", ErrInvalidSceneEntitlement)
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
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin scene package entitlement revoke: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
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
	if affected == 0 {
		_ = tx.Rollback()
		return s.classifySceneEntitlementTarget(ctx, ownerID, worldID, packageID, userID)
	}
	// Revoke every outstanding token for this package/user. If another access
	// path still authorizes the user, a new short-lived grant can be issued.
	if _, err := tx.ExecContext(ctx, `
		UPDATE scene_download_grants SET revoked_at = now()
		WHERE user_id = $1 AND world_id = $2 AND scene_package_id = $3
		  AND revoked_at IS NULL
	`, userID, worldID, packageID); err != nil {
		return fmt.Errorf("revoke outstanding scene download grants: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit scene package entitlement revoke: %w", err)
	}
	return nil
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
