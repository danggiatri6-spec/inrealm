package world

import (
	"context"
	"database/sql"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

const (
	sceneGrantIssuer = "inrealm"
	sceneGrantAudience = "inrealm-scene-origin"
	sceneGrantScope = "scene-package:read"
	sceneGrantTTL = 5 * time.Minute
)

var (
	ErrSceneGrantUnavailable = errors.New("scene download grant signing is not configured")
	ErrSceneGrantRegistryUnavailable = errors.New("scene download grant registry is unavailable")
)

type ScenePackageDownloadInfo struct {
	ID string `json:"package_id"`
	WorldID string `json:"world_id"`
	SceneID string `json:"scene_id"`
	Version string `json:"version"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

type SceneDownloadPackageStore interface {
	GetScenePackageDownloadInfo(ctx context.Context, worldID, packageID string) (ScenePackageDownloadInfo, error)
	GetScenePackageAccess(ctx context.Context, userID, worldID, packageID string) (ScenePackageAccess, error)
	RecordSceneDownloadGrant(ctx context.Context, claims SceneDownloadGrantClaims) error
}

type SceneDownloadGrantRegistry interface {
	IsSceneDownloadGrantActive(ctx context.Context, claims SceneDownloadGrantClaims, now time.Time) (bool, error)
}

// VerifySceneDownloadGrantWithRegistry adds online revocation checking to the
// cryptographic and expiry checks. Private delivery origins MUST use this
// function (or an equivalent registry check) rather than the stateless verifier.
func VerifySceneDownloadGrantWithRegistry(ctx context.Context, token string, publicKey ed25519.PublicKey, now time.Time, registry SceneDownloadGrantRegistry) (SceneDownloadGrantClaims, error) {
	claims, err := VerifySceneDownloadGrant(token, publicKey, now)
	if err != nil {
		return SceneDownloadGrantClaims{}, err
	}
	if registry == nil {
		return SceneDownloadGrantClaims{}, ErrSceneGrantRegistryUnavailable
	}
	active, err := registry.IsSceneDownloadGrantActive(ctx, claims, now)
	if err != nil {
		return SceneDownloadGrantClaims{}, fmt.Errorf("%w: %v", ErrSceneGrantRegistryUnavailable, err)
	}
	if !active {
		return SceneDownloadGrantClaims{}, errors.New("scene download grant is revoked or unavailable")
	}
	return claims, nil
}

type SceneDownloadGrantClaims struct {
	Issuer string `json:"iss"`
	Audience string `json:"aud"`
	Subject string `json:"sub"`
	WorldID string `json:"world_id"`
	PackageID string `json:"package_id"`
	SceneID string `json:"scene_id"`
	Version string `json:"version"`
	ManifestSHA256 string `json:"manifest_sha256"`
	Scope string `json:"scope"`
	TokenID string `json:"jti"`
	DeploymentID string `json:"deployment_id,omitempty"`
	TargetWorldID string `json:"target_world_id,omitempty"`
	IssuedAt int64 `json:"iat"`
	ExpiresAt int64 `json:"exp"`
}

// SceneGrantSigner signs short-lived, package-scoped capabilities. Only the
// private key belongs in InRealm; delivery origins need only the public key.
type SceneGrantSigner struct {
	privateKey ed25519.PrivateKey
}

func NewSceneGrantSigner(privateKey ed25519.PrivateKey) (*SceneGrantSigner, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("scene grant signing key must be an Ed25519 private key")
	}
	key := append(ed25519.PrivateKey(nil), privateKey...)
	return &SceneGrantSigner{privateKey:key}, nil
}

func NewSceneGrantSignerFromBase64(encoded string) (*SceneGrantSigner, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return nil, ErrSceneGrantUnavailable
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		key, err = base64.RawStdEncoding.DecodeString(encoded)
	}
	if err != nil {
		return nil, fmt.Errorf("decode scene grant signing key: %w", err)
	}
	signer, err := NewSceneGrantSigner(ed25519.PrivateKey(key))
	if err != nil {
		return nil, err
	}
	return signer, nil
}

func (s *SceneGrantSigner) PublicKeyBase64() string {
	if s == nil || len(s.privateKey) != ed25519.PrivateKeySize {
		return ""
	}
	return base64.StdEncoding.EncodeToString(s.privateKey.Public().(ed25519.PublicKey))
}

func (s *SceneGrantSigner) Sign(claims SceneDownloadGrantClaims) (string, error) {
	if s == nil || len(s.privateKey) != ed25519.PrivateKeySize {
		return "", ErrSceneGrantUnavailable
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("encode scene download grant: %w", err)
	}
	message := base64.RawURLEncoding.EncodeToString(payload)
	signature := ed25519.Sign(s.privateKey, []byte(message))
	return message + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

// VerifySceneDownloadGrant validates a grant at a private delivery origin. The
// origin must additionally enforce that the requested object belongs to the
// exact world/package/version named in the claims.
func VerifySceneDownloadGrant(token string, publicKey ed25519.PublicKey, now time.Time) (SceneDownloadGrantClaims, error) {
	var claims SceneDownloadGrantClaims
	if len(token) == 0 || len(token) > 4096 || len(publicKey) != ed25519.PublicKeySize {
		return claims, errors.New("invalid scene download grant")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return claims, errors.New("invalid scene download grant")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(signature) != ed25519.SignatureSize || !ed25519.Verify(publicKey, []byte(parts[0]), signature) {
		return claims, errors.New("invalid scene download grant signature")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return claims, errors.New("invalid scene download grant payload")
	}
	decoder := json.NewDecoder(strings.NewReader(string(payload)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&claims); err != nil {
		return SceneDownloadGrantClaims{}, errors.New("invalid scene download grant claims")
	}
	nowUnix := now.UTC().Unix()
	if claims.Issuer != sceneGrantIssuer || claims.Audience != sceneGrantAudience ||
		claims.Scope != sceneGrantScope || claims.Subject == "" || claims.WorldID == "" ||
		claims.PackageID == "" || claims.SceneID == "" || claims.Version == "" ||
		!sha256Pattern.MatchString(claims.ManifestSHA256) || claims.TokenID == "" ||
		((claims.DeploymentID == "") != (claims.TargetWorldID == "")) ||
		(claims.DeploymentID != "" && (!uuidPattern.MatchString(claims.DeploymentID) || !uuidPattern.MatchString(claims.TargetWorldID))) ||
		claims.IssuedAt > nowUnix+30 || claims.ExpiresAt <= nowUnix ||
		claims.ExpiresAt <= claims.IssuedAt || claims.ExpiresAt-claims.IssuedAt > int64(sceneGrantTTL.Seconds()) {
		return SceneDownloadGrantClaims{}, errors.New("scene download grant is expired or has invalid scope")
	}
	return claims, nil
}


type SceneDownloadGrantHandler struct {
	Worlds Store
	Packages SceneDownloadPackageStore
	Signer *SceneGrantSigner
	Now func() time.Time
}

type sceneDownloadGrantResponse struct {
	Token string `json:"token"`
	TokenType string `json:"token_type"`
	Audience string `json:"audience"`
	Scope string `json:"scope"`
	ExpiresAt time.Time `json:"expires_at"`
	PackageID string `json:"package_id"`
	Version string `json:"version"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

func (h SceneDownloadGrantHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/worlds/{worldID}/scenes/{packageID}/download-grants", auth.Middleware(http.HandlerFunc(h.issue)))
}

func (h SceneDownloadGrantHandler) issue(w http.ResponseWriter, r *http.Request) {
	worldID, packageID := r.PathValue("worldID"), r.PathValue("packageID")
	if !uuidPattern.MatchString(worldID) || !uuidPattern.MatchString(packageID) {
		writeError(w, http.StatusBadRequest, "invalid_id", "worldID and packageID must be UUIDs")
		return
	}
	if h.Signer == nil {
		writeError(w, http.StatusServiceUnavailable, "download_grants_unavailable", "scene download authorization is not configured")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	if _, err := h.Worlds.Get(r.Context(), principal.UserID, worldID); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "world not found or not visible")
		} else {
			writeError(w, http.StatusInternalServerError, "internal_error", "could not authorize world access")
		}
		return
	}
	access, err := h.Packages.GetScenePackageAccess(r.Context(), principal.UserID, worldID, packageID)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "published scene package not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not evaluate scene entitlement")
		return
	}
	if !access.Allowed {
		writeError(w, http.StatusForbidden, "scene_access_denied", "an active scene entitlement is required")
		return
	}
	info, err := h.Packages.GetScenePackageDownloadInfo(r.Context(), worldID, packageID)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "published scene package not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not load scene package download metadata")
		return
	}
	now := time.Now().UTC()
	if h.Now != nil {
		now = h.Now().UTC()
	}
	randomID := make([]byte, 16)
	if _, err := rand.Read(randomID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not create scene download grant")
		return
	}
	// Keep the advertised timestamp identical to the integer Unix expiry in the signed claims.
	now = time.Unix(now.Unix(), 0).UTC()
	expires := now.Add(sceneGrantTTL)
	if access.ExpiresAt != nil && access.ExpiresAt.Before(expires) {
		expires = time.Unix(access.ExpiresAt.UTC().Unix(), 0).UTC()
	}
	if !expires.After(now) {
		writeError(w, http.StatusForbidden, "scene_access_denied", "scene entitlement expires before a download grant can be issued")
		return
	}
	claims := SceneDownloadGrantClaims{
		Issuer:sceneGrantIssuer, Audience:sceneGrantAudience, Subject:principal.UserID,
		WorldID:worldID, PackageID:packageID, SceneID:info.SceneID, Version:info.Version,
		ManifestSHA256:info.ManifestSHA256, Scope:sceneGrantScope,
		TokenID:base64.RawURLEncoding.EncodeToString(randomID),
		IssuedAt:now.Unix(), ExpiresAt:expires.Unix(),
	}
	token, err := h.Signer.Sign(claims)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "download_grants_unavailable", "scene download authorization is not configured")
		return
	}
	// Persist the opaque jti before returning the bearer token. Delivery origins
	// consult this registry on every request, making revocation effective immediately.
	if err := h.Packages.RecordSceneDownloadGrant(r.Context(), claims); err != nil {
		writeError(w, http.StatusServiceUnavailable, "download_grants_unavailable", "scene download authorization registry is unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusCreated, sceneDownloadGrantResponse{
		Token:token, TokenType:"Bearer", Audience:sceneGrantAudience, Scope:sceneGrantScope,
		ExpiresAt:expires, PackageID:info.ID, Version:info.Version, ManifestSHA256:info.ManifestSHA256,
	})
}


func (s SQLStore) GetScenePackageDownloadInfo(ctx context.Context, worldID, packageID string) (ScenePackageDownloadInfo, error) {
	var item ScenePackageDownloadInfo
	err := s.DB.QueryRowContext(ctx, `
		SELECT p.id::text, p.world_id::text, p.scene_id, p.version, p.manifest_sha256
		FROM world_scene_packages p
		JOIN worlds w ON w.id = p.world_id
		WHERE p.world_id = $1 AND p.id = $2
		  AND p.status = 'published' AND w.lifecycle_state = 'active'
	`, worldID, packageID).Scan(
		&item.ID, &item.WorldID, &item.SceneID, &item.Version, &item.ManifestSHA256)
	if errors.Is(err, sql.ErrNoRows) {
		return ScenePackageDownloadInfo{}, ErrNotFound
	}
	if err != nil {
		return ScenePackageDownloadInfo{}, fmt.Errorf("load scene package download metadata: %w", err)
	}
	return item, nil
}


// RecordSceneDownloadGrant persists only the opaque token ID and its exact
// authorization scope. The signed bearer token itself is never stored.
func (s SQLStore) RecordSceneDownloadGrant(ctx context.Context, claims SceneDownloadGrantClaims) error {
	result, err := s.DB.ExecContext(ctx, `
		INSERT INTO scene_download_grants
			(token_id, user_id, world_id, scene_package_id, issued_at, expires_at, deployment_id, target_world_id)
		SELECT $1, $2, $3, p.id, to_timestamp($4), to_timestamp($5), NULLIF($10, '')::uuid, NULLIF($11, '')::uuid
		FROM world_scene_packages p
		JOIN worlds w ON w.id = p.world_id
		WHERE p.id = $6 AND p.world_id = $3
		  AND p.scene_id = $7 AND p.version = $8
		  AND p.manifest_sha256 = $9 AND p.status = 'published'
		  AND w.lifecycle_state = 'active'
		  AND ((NULLIF($10, '') IS NULL AND NULLIF($11, '') IS NULL) OR EXISTS (
		    SELECT 1 FROM scene_deployments d JOIN worlds target ON target.id=d.target_world_id AND target.lifecycle_state='active'
		    WHERE d.id=NULLIF($10, '')::uuid AND d.target_world_id=NULLIF($11, '')::uuid
		      AND d.source_world_id=p.world_id AND d.source_package_id=p.id AND d.status='active'
		      AND (target.owner_user_id=$2 OR target.visibility='public' OR EXISTS (
		        SELECT 1 FROM world_memberships m WHERE m.world_id=target.id AND m.user_id=$2))
		  ))
	`, claims.TokenID, claims.Subject, claims.WorldID, claims.IssuedAt,
		claims.ExpiresAt, claims.PackageID, claims.SceneID, claims.Version,
		claims.ManifestSHA256, claims.DeploymentID, claims.TargetWorldID)
	if err != nil {
		return fmt.Errorf("record scene download grant: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read scene download grant insert result: %w", err)
	}
	if affected != 1 {
		return ErrNotFound
	}
	return nil
}

// IsSceneDownloadGrantActive is the online revocation check required at the
// private origin. It also binds the jti to every signed scope field.
func (s SQLStore) IsSceneDownloadGrantActive(ctx context.Context, claims SceneDownloadGrantClaims, now time.Time) (bool, error) {
	var active bool
	err := s.DB.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM scene_download_grants g
			JOIN world_scene_packages p ON p.id = g.scene_package_id
			JOIN worlds w ON w.id = g.world_id
			WHERE g.token_id = $1 AND g.user_id = $2 AND g.world_id = $3
			  AND g.scene_package_id = $4 AND g.issued_at = to_timestamp($5)
			  AND g.expires_at = to_timestamp($6) AND g.revoked_at IS NULL
			  AND g.expires_at > $7 AND p.scene_id = $8 AND p.version = $9
			  AND p.manifest_sha256 = $10 AND p.status = 'published'
			  AND w.lifecycle_state = 'active'
			  AND g.deployment_id IS NOT DISTINCT FROM NULLIF($11, '')::uuid
			  AND g.target_world_id IS NOT DISTINCT FROM NULLIF($12, '')::uuid
		)
	`, claims.TokenID, claims.Subject, claims.WorldID, claims.PackageID,
		claims.IssuedAt, claims.ExpiresAt, now.UTC(), claims.SceneID,
		claims.Version, claims.ManifestSHA256, claims.DeploymentID, claims.TargetWorldID).Scan(&active)
	if err != nil {
		return false, fmt.Errorf("check scene download grant registry: %w", err)
	}
	if !active {
		return false, nil
	}
	if claims.DeploymentID != "" {
		verified, info, err := s.sceneDeploymentGrantClaims(ctx, claims.Subject, claims.DeploymentID,
			time.Unix(claims.IssuedAt, 0).UTC(), time.Unix(claims.ExpiresAt, 0).UTC(), claims.TokenID)
		if errors.Is(err, ErrRuntimeAccess) || errors.Is(err, ErrNotFound) { return false, nil }
		if err != nil { return false, fmt.Errorf("recheck deployment grant access: %w", err) }
		return verified.DeploymentID == claims.DeploymentID && verified.TargetWorldID == claims.TargetWorldID &&
			verified.ExpiresAt == claims.ExpiresAt && info.WorldID == claims.WorldID && info.ID == claims.PackageID &&
			info.SceneID == claims.SceneID && info.Version == claims.Version &&
			info.ManifestSHA256 == claims.ManifestSHA256, nil
	}
	if _, err := s.Get(ctx, claims.Subject, claims.WorldID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("recheck current world membership: %w", err)
	}
	access, err := s.GetScenePackageAccess(ctx, claims.Subject, claims.WorldID, claims.PackageID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("recheck current scene package entitlement: %w", err)
	}
	if !access.Allowed {
		return false, nil
	}
	if access.ExpiresAt != nil && claims.ExpiresAt > access.ExpiresAt.UTC().Unix() {
		return false, nil
	}
	return true, nil
}
