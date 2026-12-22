package world

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	ErrSceneClaimInvalid = errors.New("invalid scene claim key")
	ErrSceneClaimUnavailable = errors.New("scene claim key is expired, revoked, or already claimed")
	ErrSceneClaimForbidden = errors.New("caller cannot issue a scene claim key")
)

var sceneClaimKeyPattern = regexp.MustCompile(`^IRSC-[A-Z2-7]{52}$`)

type SceneClaimKey struct {
	ID string `json:"id"`
	WorldID string `json:"world_id"`
	ScenePackageID string `json:"scene_package_id"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type ClaimedScene struct {
	EntitlementID string `json:"entitlement_id"`
	WorldID string `json:"world_id"`
	ScenePackageID string `json:"scene_package_id"`
	SceneID string `json:"scene_id"`
	Version string `json:"version"`
	Name string `json:"name"`
	StartsAt time.Time `json:"starts_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	ClaimedAt time.Time `json:"claimed_at"`
}

type SceneClaimStore interface {
	RedeemSceneClaimKey(ctx context.Context, userID, rawKey string) (ClaimedScene, error)
	ListClaimedScenes(ctx context.Context, userID string) ([]ClaimedScene, error)
}

// IssueSceneClaimKey is an internal fulfillment boundary. Call it only after a
// trusted order/promotion workflow has authorized the exact package and license.
// There is deliberately no public issuance endpoint and no client payment flag.
func (s SQLStore) IssueSceneClaimKey(ctx context.Context, issuerID, worldID, packageID, sourceReference string, expiresAt *time.Time) (string, SceneClaimKey, error) {
	sourceReference = strings.TrimSpace(sourceReference)
	if len(sourceReference) == 0 || len(sourceReference) > 200 || !uuidPattern.MatchString(worldID) || !uuidPattern.MatchString(packageID) {
		return "", SceneClaimKey{}, ErrSceneClaimInvalid
	}
	if expiresAt != nil && !expiresAt.After(time.Now().UTC()) {
		return "", SceneClaimKey{}, ErrSceneClaimInvalid
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", SceneClaimKey{}, fmt.Errorf("generate scene claim key: %w", err)
	}
	rawKey := "IRSC-" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(random)
	digest := sha256.Sum256([]byte(rawKey))
	digestHex := hex.EncodeToString(digest[:])

	var item SceneClaimKey
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO scene_claim_keys(world_id, scene_package_id, key_sha256, source_reference, issued_by, expires_at)
		SELECT w.id, p.id, $4, $5, $3, $6
		FROM worlds w
		JOIN world_scene_packages p ON p.world_id = w.id AND p.id = $2 AND p.status = 'published'
		WHERE w.id = $1 AND w.lifecycle_state = 'active'
		  AND (w.owner_user_id = $3 OR EXISTS (
			SELECT 1 FROM world_memberships m
			WHERE m.world_id = w.id AND m.user_id = $3 AND m.membership_role IN ('owner', 'admin')
		  ))
		RETURNING id::text, world_id::text, scene_package_id::text, expires_at, created_at
	`, worldID, packageID, issuerID, digestHex, sourceReference, expiresAt).Scan(
		&item.ID, &item.WorldID, &item.ScenePackageID, &item.ExpiresAt, &item.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", SceneClaimKey{}, ErrSceneClaimForbidden
	}
	if err != nil {
		return "", SceneClaimKey{}, fmt.Errorf("persist scene claim key: %w", err)
	}
	return rawKey, item, nil
}

func (s SQLStore) RedeemSceneClaimKey(ctx context.Context, userID, rawKey string) (ClaimedScene, error) {
	rawKey = strings.TrimSpace(strings.ToUpper(rawKey))
	if !sceneClaimKeyPattern.MatchString(rawKey) {
		return ClaimedScene{}, ErrSceneClaimInvalid
	}
	digest := sha256.Sum256([]byte(rawKey))
	digestHex := hex.EncodeToString(digest[:])
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return ClaimedScene{}, fmt.Errorf("begin scene claim redemption: %w", err)
	}
	defer tx.Rollback()

	var keyID, worldID, packageID string
	var expiresAt sql.NullTime
	var claimedAt sql.NullTime
	var revokedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `
		SELECT k.id::text, k.world_id::text, k.scene_package_id::text,
		       k.expires_at, k.claimed_at, k.revoked_at
		FROM scene_claim_keys k
		JOIN world_scene_packages p ON p.id = k.scene_package_id AND p.world_id = k.world_id
		JOIN worlds w ON w.id = k.world_id
		JOIN users u ON u.id = $2 AND u.status = 'active'
		WHERE k.key_sha256 = $1 AND p.status = 'published' AND w.lifecycle_state = 'active'
		FOR UPDATE OF k
	`, digestHex, userID).Scan(&keyID, &worldID, &packageID, &expiresAt, &claimedAt, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ClaimedScene{}, ErrSceneClaimUnavailable
	}
	if err != nil {
		return ClaimedScene{}, fmt.Errorf("load scene claim key: %w", err)
	}
	now := time.Now().UTC()
	if claimedAt.Valid || revokedAt.Valid || (expiresAt.Valid && !expiresAt.Time.After(now)) {
		return ClaimedScene{}, ErrSceneClaimUnavailable
	}

	var item ClaimedScene
	var entitlementUserID, entitlementPackageID string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_scene_entitlements
			(user_id, scene_package_id, source_type, source_reference, starts_at)
		VALUES ($1, $2, 'purchase', $3, $4)
		RETURNING id::text, user_id::text, scene_package_id::text, starts_at, expires_at
	`, userID, packageID, keyID, now).Scan(
		&item.EntitlementID, &entitlementUserID, &entitlementPackageID, &item.StartsAt, &item.ExpiresAt)
	if err != nil {
		return ClaimedScene{}, fmt.Errorf("create purchased scene entitlement: %w", err)
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE scene_claim_keys SET claimed_by = $2, claimed_at = $3
		WHERE id = $1 AND claimed_at IS NULL AND revoked_at IS NULL
	`, keyID, userID, now)
	if err != nil {
		return ClaimedScene{}, fmt.Errorf("mark scene claim key redeemed: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		if err != nil { return ClaimedScene{}, fmt.Errorf("read scene claim update result: %w", err) }
		return ClaimedScene{}, ErrSceneClaimUnavailable
	}
	err = tx.QueryRowContext(ctx, `
		SELECT p.world_id::text, p.id::text, p.scene_id, p.version, p.name, k.claimed_at
		FROM world_scene_packages p
		JOIN scene_claim_keys k ON k.scene_package_id = p.id
		WHERE k.id = $1
	`, keyID).Scan(&item.WorldID, &item.ScenePackageID, &item.SceneID, &item.Version, &item.Name, &item.ClaimedAt)
	if err != nil {
		return ClaimedScene{}, fmt.Errorf("load claimed scene details: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return ClaimedScene{}, fmt.Errorf("commit scene claim redemption: %w", err)
	}
	return item, nil
}

func (s SQLStore) ListClaimedScenes(ctx context.Context, userID string) ([]ClaimedScene, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT e.id::text, p.world_id::text, p.id::text, p.scene_id, p.version, p.name,
		       e.starts_at, e.expires_at, k.claimed_at
		FROM world_scene_entitlements e
		JOIN scene_claim_keys k ON k.id::text = e.source_reference
		JOIN world_scene_packages p ON p.id = e.scene_package_id
		JOIN worlds w ON w.id = p.world_id
		WHERE e.user_id = $1 AND e.source_type = 'purchase'
		  AND e.revoked_at IS NULL AND e.starts_at <= now()
		  AND (e.expires_at IS NULL OR e.expires_at > now())
		  AND p.status = 'published' AND w.lifecycle_state = 'active'
		ORDER BY k.claimed_at DESC, p.name
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("list claimed scenes: %w", err)
	}
	defer rows.Close()
	items := make([]ClaimedScene, 0)
	for rows.Next() {
		var item ClaimedScene
		if err := rows.Scan(&item.EntitlementID, &item.WorldID, &item.ScenePackageID,
			&item.SceneID, &item.Version, &item.Name, &item.StartsAt, &item.ExpiresAt, &item.ClaimedAt); err != nil {
			return nil, fmt.Errorf("scan claimed scene: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate claimed scenes: %w", err)
	}
	return items, nil
}
