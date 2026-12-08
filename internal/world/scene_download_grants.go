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

var ErrSceneGrantUnavailable = errors.New("scene download grant signing is not configured")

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
