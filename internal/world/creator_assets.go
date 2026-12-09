package world

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

const (
	MaxCreatorAssetBytes int64 = 256 << 20
	creatorAssetRootEnv = "INREALM_CREATOR_ASSET_ROOT"
)

var (
	ErrCreatorAssetNotFound = errors.New("creator asset not found")
	ErrCreatorAssetInvalid = errors.New("creator asset content is invalid")
)

type CreatorAsset struct {
	ID string `json:"id"`
	DisplayName string `json:"display_name"`
	Kind string `json:"kind"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type CreatorAssetVersion struct {
	AssetID string `json:"asset_id"`
	Version int64 `json:"version"`
	MediaType string `json:"media_type"`
	ContentSHA256 string `json:"content_sha256"`
	ByteSize int64 `json:"byte_size"`
	CreatedAt time.Time `json:"created_at"`
}

type CreateCreatorAssetInput struct {
	DisplayName string `json:"display_name"`
	Kind string `json:"kind"`
}

type CreatorAssetStore interface {
	CreateCreatorAsset(context.Context, string, CreateCreatorAssetInput) (CreatorAsset, error)
	ListCreatorAssets(context.Context, string) ([]CreatorAsset, error)
	ListCreatorAssetVersions(context.Context, string, string) ([]CreatorAssetVersion, error)
	CommitCreatorAssetVersion(context.Context, string, string, string, string, int64, string) (CreatorAssetVersion, error)
}

type SQLCreatorAssetStore struct { DB *sql.DB }

func validateCreatorAssetMetadata(in CreateCreatorAssetInput) (CreateCreatorAssetInput, error) {
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.Kind = strings.TrimSpace(in.Kind)
	if in.DisplayName == "" || len(in.DisplayName) > 160 {
		return in, errors.New("display_name must be 1 to 160 characters")
	}
	switch in.Kind {
	case "model", "texture", "material", "audio", "animation", "script", "other":
	default:
		return in, errors.New("kind must be model, texture, material, audio, animation, script or other")
	}
	return in, nil
}

func (s SQLCreatorAssetStore) CreateCreatorAsset(ctx context.Context, ownerID string, in CreateCreatorAssetInput) (CreatorAsset, error) {
	in, err := validateCreatorAssetMetadata(in)
	if err != nil { return CreatorAsset{}, err }
	var item CreatorAsset
	err = s.DB.QueryRowContext(ctx, `
		INSERT INTO creator_assets(owner_user_id, display_name, asset_kind)
		VALUES($1,$2,$3)
		RETURNING id::text, display_name, asset_kind, created_at, updated_at
	`, ownerID, in.DisplayName, in.Kind).Scan(&item.ID, &item.DisplayName, &item.Kind, &item.CreatedAt, &item.UpdatedAt)
	if err != nil { return CreatorAsset{}, fmt.Errorf("create creator asset: %w", err) }
	return item, nil
}

func (s SQLCreatorAssetStore) ListCreatorAssets(ctx context.Context, ownerID string) ([]CreatorAsset, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id::text, display_name, asset_kind, created_at, updated_at
		FROM creator_assets WHERE owner_user_id=$1 AND archived_at IS NULL
		ORDER BY updated_at DESC, id
	`, ownerID)
	if err != nil { return nil, fmt.Errorf("list creator assets: %w", err) }
	defer rows.Close()
	items := make([]CreatorAsset, 0)
	for rows.Next() {
		var item CreatorAsset
		if err := rows.Scan(&item.ID, &item.DisplayName, &item.Kind, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan creator asset: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil { return nil, fmt.Errorf("iterate creator assets: %w", err) }
	return items, nil
}

func (s SQLCreatorAssetStore) ListCreatorAssetVersions(ctx context.Context, ownerID, assetID string) ([]CreatorAssetVersion, error) {
	var ownedID string
	err := s.DB.QueryRowContext(ctx, `
		SELECT id::text FROM creator_assets
		WHERE id=$1 AND owner_user_id=$2 AND archived_at IS NULL
	`, assetID, ownerID).Scan(&ownedID)
	if errors.Is(err, sql.ErrNoRows) { return nil, ErrCreatorAssetNotFound }
	if err != nil { return nil, fmt.Errorf("authorize creator asset versions: %w", err) }
	rows, err := s.DB.QueryContext(ctx, `
		SELECT asset_id::text, version, media_type, content_sha256, byte_size, created_at
		FROM creator_asset_versions WHERE asset_id=$1 ORDER BY version DESC
	`, assetID)
	if err != nil { return nil, fmt.Errorf("list creator asset versions: %w", err) }
	defer rows.Close()
	items := make([]CreatorAssetVersion, 0)
	for rows.Next() {
		var item CreatorAssetVersion
		if err := rows.Scan(&item.AssetID, &item.Version, &item.MediaType, &item.ContentSHA256, &item.ByteSize, &item.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan creator asset version: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil { return nil, fmt.Errorf("iterate creator asset versions: %w", err) }
	return items, nil
}

func (s SQLCreatorAssetStore) CommitCreatorAssetVersion(ctx context.Context, ownerID, assetID, mediaType, digest string, size int64, storageKey string) (CreatorAssetVersion, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return CreatorAssetVersion{}, fmt.Errorf("begin creator asset version: %w", err) }
	defer tx.Rollback()
	var lockedID, assetKind string
	err = tx.QueryRowContext(ctx, `
		SELECT id::text, asset_kind FROM creator_assets
		WHERE id=$1 AND owner_user_id=$2 AND archived_at IS NULL FOR UPDATE
	`, assetID, ownerID).Scan(&lockedID, &assetKind)
	if errors.Is(err, sql.ErrNoRows) { return CreatorAssetVersion{}, ErrCreatorAssetNotFound }
	if err != nil { return CreatorAssetVersion{}, fmt.Errorf("authorize creator asset: %w", err) }
	if !creatorAssetMediaTypeAllowed(assetKind, mediaType) {
		return CreatorAssetVersion{}, fmt.Errorf("%w: media type is not allowed for asset kind %q", ErrCreatorAssetInvalid, assetKind)
	}
	var version int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(version),0)+1 FROM creator_asset_versions WHERE asset_id=$1
	`, assetID).Scan(&version); err != nil { return CreatorAssetVersion{}, fmt.Errorf("allocate creator asset version: %w", err) }
	var item CreatorAssetVersion
	err = tx.QueryRowContext(ctx, `
		INSERT INTO creator_asset_versions(asset_id, owner_user_id, version, media_type, content_sha256, byte_size, storage_key, created_by)
		VALUES($1,$2,$3,$4,$5,$6,$7,$2)
		RETURNING asset_id::text, version, media_type, content_sha256, byte_size, created_at
	`, assetID, ownerID, version, mediaType, digest, size, storageKey).Scan(
		&item.AssetID, &item.Version, &item.MediaType, &item.ContentSHA256, &item.ByteSize, &item.CreatedAt)
	if err != nil { return CreatorAssetVersion{}, fmt.Errorf("insert immutable creator asset version: %w", err) }
	if _, err := tx.ExecContext(ctx, `UPDATE creator_assets SET updated_at=now() WHERE id=$1 AND owner_user_id=$2`, assetID, ownerID); err != nil {
		return CreatorAssetVersion{}, fmt.Errorf("update creator asset timestamp: %w", err)
	}
	if err := tx.Commit(); err != nil { return CreatorAssetVersion{}, fmt.Errorf("commit creator asset version: %w", err) }
	return item, nil
}

type CreatorAssetsHandler struct {
	Store CreatorAssetStore
	root string
}

func NewCreatorAssetsHandler(root string, store CreatorAssetStore) (*CreatorAssetsHandler, error) {
	if store == nil { return nil, errors.New("creator asset store is required") }
	if strings.TrimSpace(root) == "" { return nil, errors.New("creator asset storage root is required") }
	if err := os.MkdirAll(root, 0o750); err != nil { return nil, fmt.Errorf("create creator asset storage root: %w", err) }
	abs, err := filepath.Abs(root)
	if err != nil { return nil, fmt.Errorf("resolve creator asset storage root: %w", err) }
	info, err := os.Lstat(abs)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("creator asset storage root must be a real directory, not a symlink")
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil { return nil, fmt.Errorf("resolve creator asset storage root: %w", err) }
	return &CreatorAssetsHandler{Store: store, root: resolved}, nil
}

func (h *CreatorAssetsHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("GET /api/v1/creator/assets", auth.Middleware(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/creator/assets", auth.Middleware(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/v1/creator/assets/{assetID}/versions", auth.Middleware(http.HandlerFunc(h.listVersions)))
	mux.Handle("POST /api/v1/creator/assets/{assetID}/versions", auth.Middleware(http.HandlerFunc(h.uploadVersion)))
}

func (h *CreatorAssetsHandler) list(w http.ResponseWriter, r *http.Request) {
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	items, err := h.Store.ListCreatorAssets(r.Context(), principal.UserID)
	if err != nil { writeError(w, http.StatusInternalServerError, "internal_error", "could not list creator assets"); return }
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *CreatorAssetsHandler) create(w http.ResponseWriter, r *http.Request) {
	var in CreateCreatorAssetInput
	if err := decodeJSON(w, r, &in); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
	in, err := validateCreatorAssetMetadata(in)
	if err != nil { writeError(w, http.StatusBadRequest, "invalid_asset_metadata", err.Error()); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	item, err := h.Store.CreateCreatorAsset(r.Context(), principal.UserID, in)
	if err != nil { writeError(w, http.StatusInternalServerError, "internal_error", "could not create creator asset"); return }
	writeJSON(w, http.StatusCreated, item)
}

func (h *CreatorAssetsHandler) listVersions(w http.ResponseWriter, r *http.Request) {
	assetID := r.PathValue("assetID")
	if !uuidPattern.MatchString(assetID) { writeError(w, http.StatusBadRequest, "invalid_asset_id", "assetID must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	items, err := h.Store.ListCreatorAssetVersions(r.Context(), principal.UserID, assetID)
	if errors.Is(err, ErrCreatorAssetNotFound) { writeError(w, http.StatusNotFound, "not_found", "creator asset not found"); return }
	if err != nil { writeError(w, http.StatusInternalServerError, "internal_error", "could not list creator asset versions"); return }
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *CreatorAssetsHandler) uploadVersion(w http.ResponseWriter, r *http.Request) {
	assetID := r.PathValue("assetID")
	if !uuidPattern.MatchString(assetID) { writeError(w, http.StatusBadRequest, "invalid_asset_id", "assetID must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
	if mediaType == "" { writeError(w, http.StatusUnsupportedMediaType, "media_type_required", "Content-Type is required"); return }
	if r.ContentLength > MaxCreatorAssetBytes { writeError(w, http.StatusRequestEntityTooLarge, "asset_too_large", "asset exceeds the 256 MiB limit"); return }

	quarantine := filepath.Join(h.root, ".quarantine")
	if err := os.MkdirAll(quarantine, 0o700); err != nil { writeError(w, http.StatusInternalServerError, "storage_error", "could not prepare quarantine storage"); return }
	qInfo, err := os.Lstat(quarantine)
	if err != nil || !qInfo.IsDir() || qInfo.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusInternalServerError, "storage_error", "quarantine storage is not a real directory"); return
	}
	tmp, err := os.CreateTemp(quarantine, ".creator-asset-*.part")
	if err != nil { writeError(w, http.StatusInternalServerError, "storage_error", "could not create quarantine file"); return }
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	hash := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(http.MaxBytesReader(w, r.Body, MaxCreatorAssetBytes), MaxCreatorAssetBytes+1))
	if copyErr != nil || size <= 0 || size > MaxCreatorAssetBytes {
		_ = tmp.Close()
		var maxErr *http.MaxBytesError
		if size > MaxCreatorAssetBytes || errors.As(copyErr, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "asset_too_large", "asset exceeds the 256 MiB limit")
		} else {
			writeError(w, http.StatusBadRequest, "upload_failed", "asset upload must contain a complete non-empty body")
		}
		return
	}
	if err := tmp.Sync(); err != nil { _ = tmp.Close(); writeError(w, http.StatusInternalServerError, "storage_error", "could not sync quarantine file"); return }
	if err := tmp.Close(); err != nil { writeError(w, http.StatusInternalServerError, "storage_error", "could not close quarantine file"); return }
	prefix := make([]byte, 16)
	file, err := os.Open(tmpPath)
	if err != nil { writeError(w, http.StatusInternalServerError, "storage_error", "could not inspect quarantined asset"); return }
	n, readErr := file.Read(prefix)
	_ = file.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) { writeError(w, http.StatusInternalServerError, "storage_error", "could not inspect quarantined asset"); return }
	payloadPrefix := prefix[:n]
	if mediaType == "application/json" {
		if size > 4<<20 {
			writeError(w, http.StatusRequestEntityTooLarge, "asset_too_large", "JSON assets are limited to 4 MiB"); return
		}
		payload, readErr := os.ReadFile(tmpPath)
		if readErr != nil {
			writeError(w, http.StatusInternalServerError, "storage_error", "could not inspect quarantined JSON asset"); return
		}
		payloadPrefix = payload
	}
	if err := validateCreatorAssetPayload(mediaType, payloadPrefix, size); err != nil {
		writeError(w, http.StatusUnsupportedMediaType, "asset_validation_failed", err.Error()); return
	}

	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil { writeError(w, http.StatusInternalServerError, "storage_error", "could not allocate asset storage key"); return }
	keyID := hex.EncodeToString(random[:])
	relativeKey := filepath.ToSlash(filepath.Join("assets", keyID[:2], keyID))
	finalDir := filepath.Join(h.root, "assets", keyID[:2])
	if err := os.MkdirAll(finalDir, 0o750); err != nil { writeError(w, http.StatusInternalServerError, "storage_error", "could not prepare asset storage"); return }
	dirInfo, err := os.Lstat(finalDir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusInternalServerError, "storage_error", "asset storage directory is not valid"); return
	}
	finalPath := filepath.Join(finalDir, keyID)
	if err := os.Rename(tmpPath, finalPath); err != nil { writeError(w, http.StatusInternalServerError, "storage_error", "could not promote validated asset"); return }
	digest := hex.EncodeToString(hash.Sum(nil))
	item, err := h.Store.CommitCreatorAssetVersion(r.Context(), principal.UserID, assetID, mediaType, digest, size, relativeKey)
	if err != nil {
		_ = os.Remove(finalPath)
		if errors.Is(err, ErrCreatorAssetNotFound) { writeError(w, http.StatusNotFound, "not_found", "creator asset not found"); return }
		writeError(w, http.StatusInternalServerError, "internal_error", "could not register creator asset version")
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func creatorAssetMediaTypeAllowed(kind, mediaType string) bool {
	switch kind {
	case "model":
		return mediaType == "model/gltf-binary"
	case "texture":
		return mediaType == "image/png" || mediaType == "image/jpeg" || mediaType == "image/webp"
	case "material", "animation":
		return mediaType == "application/json"
	case "audio":
		return mediaType == "audio/ogg" || mediaType == "audio/wav" || mediaType == "audio/wave" || mediaType == "audio/mpeg"
	case "script":
		return mediaType == "text/plain" || mediaType == "application/json"
	case "other":
		return mediaType == "model/gltf-binary" || mediaType == "image/png" || mediaType == "image/jpeg" ||
			mediaType == "image/webp" || mediaType == "application/json" || mediaType == "audio/ogg" ||
			mediaType == "audio/wav" || mediaType == "audio/wave" || mediaType == "audio/mpeg" || mediaType == "text/plain"
	default:
		return false
	}
}

func validateCreatorAssetPayload(mediaType string, prefix []byte, size int64) error {
	switch mediaType {
	case "model/gltf-binary":
		if size < 20 || len(prefix) < 12 || !bytes.Equal(prefix[:4], []byte("glTF")) || prefix[4] != 2 {
			return fmt.Errorf("%w: GLB must have a glTF v2 header", ErrCreatorAssetInvalid)
		}
		if declared := int64(uint32(prefix[8]) | uint32(prefix[9])<<8 | uint32(prefix[10])<<16 | uint32(prefix[11])<<24); declared != size {
			return fmt.Errorf("%w: GLB declared length does not match upload size", ErrCreatorAssetInvalid)
		}
	case "image/png":
		if len(prefix) < 8 || !bytes.Equal(prefix[:8], []byte{137,80,78,71,13,10,26,10}) { return fmt.Errorf("%w: invalid PNG signature", ErrCreatorAssetInvalid) }
	case "image/jpeg":
		if len(prefix) < 3 || prefix[0] != 0xff || prefix[1] != 0xd8 || prefix[2] != 0xff { return fmt.Errorf("%w: invalid JPEG signature", ErrCreatorAssetInvalid) }
	case "image/webp":
		if len(prefix) < 12 || string(prefix[:4]) != "RIFF" || string(prefix[8:12]) != "WEBP" { return fmt.Errorf("%w: invalid WebP signature", ErrCreatorAssetInvalid) }
	case "application/json":
		if size > 4<<20 || int64(len(prefix)) != size || !utf8.Valid(prefix) || !json.Valid(prefix) {
			return fmt.Errorf("%w: JSON asset must be valid UTF-8 JSON and no larger than 4 MiB", ErrCreatorAssetInvalid)
		}
	case "audio/ogg":
		if len(prefix) < 4 || string(prefix[:4]) != "OggS" { return fmt.Errorf("%w: invalid Ogg signature", ErrCreatorAssetInvalid) }
	case "audio/wav", "audio/wave":
		if len(prefix) < 12 || string(prefix[:4]) != "RIFF" || string(prefix[8:12]) != "WAVE" { return fmt.Errorf("%w: invalid WAV signature", ErrCreatorAssetInvalid) }
	case "audio/mpeg":
		if len(prefix) < 3 || !(string(prefix[:3]) == "ID3" || prefix[0] == 0xff && prefix[1]&0xe0 == 0xe0) { return fmt.Errorf("%w: invalid MPEG audio signature", ErrCreatorAssetInvalid) }
	case "text/plain":
		if !utf8.Valid(prefix) { return fmt.Errorf("%w: text asset must be UTF-8", ErrCreatorAssetInvalid) }
	default:
		return fmt.Errorf("%w: unsupported media type", ErrCreatorAssetInvalid)
	}
	return nil
}
