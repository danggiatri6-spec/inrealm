package world

import (
	"context"
	"database/sql"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type SceneDeploymentEnterInput struct {
	ClientBuild string `json:"client_build"`
	ProtocolVersion int `json:"protocol_version"`
}

type SceneDeploymentEnterResult struct {
	DeploymentID string `json:"deployment_id"`
	TargetWorldID string `json:"target_world_id"`
	SourceWorldID string `json:"source_world_id"`
	SourcePackageID string `json:"source_package_id"`
	RoomKey string `json:"room_key"`
	Runtime EnterWorldResult `json:"runtime"`
	DownloadGrant sceneDownloadGrantResponse `json:"download_grant"`
}

type SceneDeploymentRuntimeHandler struct {
	Store SQLStore
	Signer *SceneGrantSigner
	Now func() time.Time
}

func (h SceneDeploymentRuntimeHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/scene-deployments/{deploymentID}/enter", auth.Middleware(http.HandlerFunc(h.enter)))
	mux.Handle("POST /api/v1/scene-deployments/{deploymentID}/download-grants", auth.Middleware(http.HandlerFunc(h.downloadGrant)))
}

func (h SceneDeploymentRuntimeHandler) enter(w http.ResponseWriter, r *http.Request) {
	deploymentID := r.PathValue("deploymentID")
	if !uuidPattern.MatchString(deploymentID) {
		writeError(w, http.StatusBadRequest, "invalid_deployment_id", "deploymentID must be a UUID")
		return
	}
	var in SceneDeploymentEnterInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	principal, ok := identity.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if h.Signer == nil {
		writeError(w, http.StatusServiceUnavailable, "download_grants_unavailable", "scene download authorization is not configured")
		return
	}
	runtime, deployment, err := h.Store.EnterSceneDeployment(r.Context(), principal.UserID, deploymentID, in)
	if err != nil {
		writeDeploymentRuntimeError(w, err)
		return
	}
	grant, err := h.issueGrant(r.Context(), principal.UserID, deploymentID)
	if err != nil {
		_ = h.Store.LeaveWorldSession(context.Background(), runtime.SessionID, principal.UserID)
		writeDeploymentRuntimeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusCreated, SceneDeploymentEnterResult{
		DeploymentID: deployment.ID, TargetWorldID: deployment.TargetWorldID,
		SourceWorldID: deployment.SourceWorldID, SourcePackageID: deployment.SourcePackageID,
		RoomKey: deployment.RoomKey, Runtime: runtime, DownloadGrant: grant,
	})
}

func (h SceneDeploymentRuntimeHandler) downloadGrant(w http.ResponseWriter, r *http.Request) {
	deploymentID := r.PathValue("deploymentID")
	if !uuidPattern.MatchString(deploymentID) {
		writeError(w, http.StatusBadRequest, "invalid_deployment_id", "deploymentID must be a UUID")
		return
	}
	if h.Signer == nil {
		writeError(w, http.StatusServiceUnavailable, "download_grants_unavailable", "scene download authorization is not configured")
		return
	}
	principal, ok := identity.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	grant, err := h.issueGrant(r.Context(), principal.UserID, deploymentID)
	if err != nil {
		writeDeploymentRuntimeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusCreated, grant)
}

func (h SceneDeploymentRuntimeHandler) issueGrant(ctx context.Context, userID, deploymentID string) (sceneDownloadGrantResponse, error) {
	now := time.Now().UTC()
	if h.Now != nil {
		now = h.Now().UTC()
	}
	now = time.Unix(now.Unix(), 0).UTC()
	var randomID [16]byte
	if _, err := rand.Read(randomID[:]); err != nil {
		return sceneDownloadGrantResponse{}, fmt.Errorf("generate deployment grant id: %w", err)
	}
	claims, info, err := h.Store.sceneDeploymentGrantClaims(ctx, userID, deploymentID, now, now.Add(sceneGrantTTL), base64.RawURLEncoding.EncodeToString(randomID[:]))
	if err != nil {
		return sceneDownloadGrantResponse{}, err
	}
	token, err := h.Signer.Sign(claims)
	if err != nil {
		return sceneDownloadGrantResponse{}, err
	}
	if err := h.Store.RecordSceneDownloadGrant(ctx, claims); err != nil {
		return sceneDownloadGrantResponse{}, fmt.Errorf("record deployment scene grant: %w", err)
	}
	return sceneDownloadGrantResponse{
		Token: token, TokenType: "Bearer", Audience: sceneGrantAudience, Scope: sceneGrantScope,
		ExpiresAt: time.Unix(claims.ExpiresAt, 0).UTC(), PackageID: info.ID,
		Version: info.Version, ManifestSHA256: info.ManifestSHA256,
	}, nil
}

func writeDeploymentRuntimeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrRuntimeAccess), errors.Is(err, ErrSceneDeploymentNotFound), errors.Is(err, ErrNotFound):
		writeError(w, http.StatusForbidden, "deployment_access_denied", "deployment or its source package is unavailable")
	case errors.Is(err, ErrRuntimeProtocol):
		writeError(w, http.StatusBadRequest, "unsupported_protocol", err.Error())
	case errors.Is(err, ErrSceneGrantUnavailable), errors.Is(err, ErrSceneGrantRegistryUnavailable):
		writeError(w, http.StatusServiceUnavailable, "download_grants_unavailable", "scene download authorization is unavailable")
	default:
		writeError(w, http.StatusInternalServerError, "deployment_runtime_failed", "could not activate Scene deployment")
	}
}

func (s SQLStore) EnterSceneDeployment(ctx context.Context, userID, deploymentID string, in SceneDeploymentEnterInput) (EnterWorldResult, SceneDeployment, error) {
	if !uuidPattern.MatchString(deploymentID) || len(in.ClientBuild) > 100 {
		return EnterWorldResult{}, SceneDeployment{}, ErrRuntimeAccess
	}
	if in.ProtocolVersion == 0 {
		in.ProtocolVersion = runtimeProtocolVersion
	}
	if in.ProtocolVersion != runtimeProtocolVersion {
		return EnterWorldResult{}, SceneDeployment{}, ErrRuntimeProtocol
	}

	var rawTicket [32]byte
	if _, err := rand.Read(rawTicket[:]); err != nil {
		return EnterWorldResult{}, SceneDeployment{}, fmt.Errorf("generate deployment websocket ticket: %w", err)
	}
	ticket := base64.RawURLEncoding.EncodeToString(rawTicket[:])
	hash := sha256.Sum256([]byte(ticket))
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return EnterWorldResult{}, SceneDeployment{}, fmt.Errorf("begin deployment runtime enter: %w", err)
	}
	defer tx.Rollback()

	var deployment SceneDeployment
	err = tx.QueryRowContext(ctx, `
		SELECT d.id::text, d.owner_user_id::text, d.target_world_id::text,
		       d.source_world_id::text, d.source_package_id::text, d.name,
		       d.skybox_id::text, d.room_key, d.grid_id, d.region_id::text,
		       d.region_handle, d.min_x, d.min_y, d.min_z, d.max_x, d.max_y,
		       d.max_z, d.status, d.revision, d.created_at, d.updated_at
		FROM scene_deployments d
		JOIN worlds target ON target.id=d.target_world_id AND target.lifecycle_state='active'
		JOIN worlds source ON source.id=d.source_world_id AND source.lifecycle_state='active'
		JOIN world_scene_packages p ON p.id=d.source_package_id
		  AND p.world_id=d.source_world_id AND p.status='published'
		WHERE d.id=$1 AND d.status='active'
		  AND (target.owner_user_id=$2 OR target.visibility='public'
		       OR EXISTS (SELECT 1 FROM world_memberships tm WHERE tm.world_id=target.id AND tm.user_id=$2))
		  AND (
		    source.owner_user_id=d.owner_user_id
		    OR (p.access_policy='world_access' AND (source.visibility='public'
		        OR EXISTS (SELECT 1 FROM world_memberships sm WHERE sm.world_id=source.id AND sm.user_id=d.owner_user_id)))
		    OR EXISTS (
		      SELECT 1 FROM world_scene_entitlements e
		      LEFT JOIN world_subscriptions sub ON sub.id=e.subscription_id
		      WHERE e.user_id=d.owner_user_id AND e.scene_package_id=p.id
		        AND e.revoked_at IS NULL AND e.starts_at<=now()
		        AND (e.expires_at IS NULL OR e.expires_at>now())
		        AND (e.source_type<>'subscription' OR (
		          sub.id IS NOT NULL AND sub.status IN ('active','trialing')
		          AND sub.current_period_start<=now() AND sub.current_period_end>now()
		          AND EXISTS (SELECT 1 FROM world_plan_scene_packages mapping
		            WHERE mapping.world_id=sub.world_id AND mapping.plan_code=sub.plan_code
		              AND mapping.scene_package_id=p.id)
		        ))
		    )
		  )
		FOR SHARE OF d, target, source, p
	`, deploymentID, userID).Scan(
		&deployment.ID, &deployment.OwnerUserID, &deployment.TargetWorldID,
		&deployment.SourceWorldID, &deployment.SourcePackageID, &deployment.Name,
		&deployment.SkyboxID, &deployment.RoomKey, &deployment.GridID, &deployment.RegionID,
		&deployment.RegionHandle, &deployment.MinX, &deployment.MinY, &deployment.MinZ,
		&deployment.MaxX, &deployment.MaxY, &deployment.MaxZ, &deployment.Status,
		&deployment.Revision, &deployment.CreatedAt, &deployment.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return EnterWorldResult{}, SceneDeployment{}, ErrRuntimeAccess
	}
	if err != nil {
		return EnterWorldResult{}, SceneDeployment{}, fmt.Errorf("authorize deployment runtime enter: %w", err)
	}

	var instanceID string
	var epoch int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_instances(world_id, scene_package_id, room_key, deployment_id, status)
		VALUES($1, $2, $3, $4, 'running')
		ON CONFLICT(world_id, scene_package_id, room_key)
		DO UPDATE SET last_activity_at=now(), updated_at=now(),
		  status=CASE WHEN world_instances.status='sleeping' THEN 'running' ELSE world_instances.status END
		WHERE world_instances.deployment_id IS NOT DISTINCT FROM EXCLUDED.deployment_id
		RETURNING id::text, runtime_epoch
	`, deployment.TargetWorldID, deployment.SourcePackageID, deployment.RoomKey, deployment.ID).Scan(&instanceID, &epoch)
	if err != nil {
		return EnterWorldResult{}, SceneDeployment{}, fmt.Errorf("resolve deployment runtime instance: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO world_instance_audio_state(instance_id) VALUES($1) ON CONFLICT(instance_id) DO NOTHING`, instanceID); err != nil {
		return EnterWorldResult{}, SceneDeployment{}, fmt.Errorf("initialize deployment room audio: %w", err)
	}
	var result EnterWorldResult
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_sessions(world_id, instance_id, user_id, status, lease_expires_at, protocol_version, client_build)
		VALUES($1, $2, $3, 'active', now()+interval '90 seconds', $4, $5)
		ON CONFLICT(instance_id, user_id) WHERE status IN ('active','suspended')
		DO UPDATE SET status='active', last_seen_at=now(), lease_expires_at=now()+interval '90 seconds',
		  protocol_version=EXCLUDED.protocol_version, client_build=EXCLUDED.client_build
		RETURNING id::text, last_ack_server_sequence
	`, deployment.TargetWorldID, instanceID, userID, in.ProtocolVersion, in.ClientBuild).Scan(&result.SessionID, &result.LastAckServerSequence)
	if err != nil {
		return EnterWorldResult{}, SceneDeployment{}, fmt.Errorf("create deployment world session: %w", err)
	}
	expiresAt := time.Now().UTC().Add(30*time.Second)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO world_session_tickets(token_hash, session_id, user_id, world_id, instance_id, protocol_version, expires_at)
		VALUES($1,$2,$3,$4,$5,$6,$7)
	`, hash[:], result.SessionID, userID, deployment.TargetWorldID, instanceID, in.ProtocolVersion, expiresAt); err != nil {
		return EnterWorldResult{}, SceneDeployment{}, fmt.Errorf("create deployment websocket ticket: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return EnterWorldResult{}, SceneDeployment{}, fmt.Errorf("commit deployment runtime enter: %w", err)
	}
	result.WorldInstanceID = instanceID
	result.RuntimeEpoch = epoch
	result.WSTicket = ticket
	result.WSTicketExpiresAt = expiresAt
	result.RealtimePath = "/api/v1/instances/" + instanceID + "/realtime"
	return result, deployment, nil
}

func (s SQLStore) sceneDeploymentGrantClaims(ctx context.Context, userID, deploymentID string, now, expires time.Time, tokenID string) (SceneDownloadGrantClaims, ScenePackageDownloadInfo, error) {
	var claims SceneDownloadGrantClaims
	var info ScenePackageDownloadInfo
	var deploymentOwnerID string
	err := s.DB.QueryRowContext(ctx, `
		SELECT d.id::text, d.target_world_id::text, d.source_world_id::text,
		       p.id::text, p.scene_id, p.version, p.manifest_sha256, d.owner_user_id::text
		FROM scene_deployments d
		JOIN worlds target ON target.id=d.target_world_id AND target.lifecycle_state='active'
		JOIN worlds source ON source.id=d.source_world_id AND source.lifecycle_state='active'
		JOIN world_scene_packages p ON p.id=d.source_package_id
		  AND p.world_id=d.source_world_id AND p.status='published'
		WHERE d.id=$1 AND d.status='active'
		  AND (target.owner_user_id=$2 OR target.visibility='public'
		       OR EXISTS (SELECT 1 FROM world_memberships tm WHERE tm.world_id=target.id AND tm.user_id=$2))
		  AND (
		    source.owner_user_id=d.owner_user_id
		    OR (p.access_policy='world_access' AND (source.visibility='public'
		        OR EXISTS (SELECT 1 FROM world_memberships sm WHERE sm.world_id=source.id AND sm.user_id=d.owner_user_id)))
		    OR EXISTS (
		      SELECT 1 FROM world_scene_entitlements e
		      LEFT JOIN world_subscriptions sub ON sub.id=e.subscription_id
		      WHERE e.user_id=d.owner_user_id AND e.scene_package_id=p.id
		        AND e.revoked_at IS NULL AND e.starts_at<=now()
		        AND (e.expires_at IS NULL OR e.expires_at>now())
		        AND (e.source_type<>'subscription' OR (
		          sub.id IS NOT NULL AND sub.status IN ('active','trialing')
		          AND sub.current_period_start<=now() AND sub.current_period_end>now()
		          AND EXISTS (SELECT 1 FROM world_plan_scene_packages mapping
		            WHERE mapping.world_id=sub.world_id AND mapping.plan_code=sub.plan_code
		              AND mapping.scene_package_id=p.id)
		        ))
		    )
		  )
	`, deploymentID, userID).Scan(
		&claims.DeploymentID, &claims.TargetWorldID, &claims.WorldID,
		&info.ID, &info.SceneID, &info.Version, &info.ManifestSHA256, &deploymentOwnerID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return SceneDownloadGrantClaims{}, ScenePackageDownloadInfo{}, ErrRuntimeAccess
	}
	if err != nil {
		return SceneDownloadGrantClaims{}, ScenePackageDownloadInfo{}, fmt.Errorf("authorize deployment download grant: %w", err)
	}
	info.WorldID = claims.WorldID
	ownerAccess, err := s.GetScenePackageAccess(ctx, deploymentOwnerID, claims.WorldID, info.ID)
	if err != nil || !ownerAccess.Allowed {
		return SceneDownloadGrantClaims{}, ScenePackageDownloadInfo{}, ErrRuntimeAccess
	}
	if ownerAccess.ExpiresAt != nil && expires.After(*ownerAccess.ExpiresAt) {
		expires = time.Unix(ownerAccess.ExpiresAt.UTC().Unix(), 0).UTC()
	}
	if !expires.After(now) {
		return SceneDownloadGrantClaims{}, ScenePackageDownloadInfo{}, ErrRuntimeAccess
	}
	claims.Issuer, claims.Audience, claims.Subject = sceneGrantIssuer, sceneGrantAudience, userID
	claims.PackageID, claims.SceneID, claims.Version = info.ID, info.SceneID, info.Version
	claims.ManifestSHA256, claims.Scope, claims.TokenID = info.ManifestSHA256, sceneGrantScope, tokenID
	claims.IssuedAt, claims.ExpiresAt = now.Unix(), expires.Unix()
	return claims, info, nil
}
