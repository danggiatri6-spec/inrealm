package scenedelivery

import (
	"context"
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

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

const (
	MaxUploadBytes int64 = 600 << 20
	MaxActiveUploads = 3
	UploadSessionTTL = time.Hour
)

var (
	ErrUploadForbidden = errors.New("upload session is not owned by caller")
	ErrUploadUnavailable = errors.New("upload session unavailable")
	ErrUploadLimit = errors.New("active upload session limit reached")
)

type UploadSession struct {
	ID string `json:"id"`
	WorldID string `json:"world_id"`
	Status string `json:"status"`
	MaxBytes int64 `json:"max_bytes"`
	ExpiresAt time.Time `json:"expires_at"`
}

type UploadStore interface {
	CreateUploadSession(context.Context, string, string) (UploadSession, error)
	ClaimUpload(context.Context, string, string) (int64, error)
	FinishUpload(context.Context, string, string, int64, string) error
	ResetUpload(context.Context, string, string) error
}

type SQLUploadStore struct { DB *sql.DB }

func (s SQLUploadStore) CreateUploadSession(ctx context.Context, ownerID, worldID string) (UploadSession, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return UploadSession{}, fmt.Errorf("begin upload session: %w", err) }
	defer tx.Rollback()
	var lockedWorld string
	if err := tx.QueryRowContext(ctx, `SELECT id::text FROM worlds WHERE id=$1 AND owner_user_id=$2 AND lifecycle_state <> 'archived' FOR UPDATE`, worldID, ownerID).Scan(&lockedWorld); err != nil {
		if errors.Is(err, sql.ErrNoRows) { return UploadSession{}, ErrUploadForbidden }
		return UploadSession{}, fmt.Errorf("authorize upload world: %w", err)
	}
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM world_scene_upload_sessions WHERE world_id=$2 AND status IN ('created','uploading') AND expires_at > now()`, ownerID, worldID).Scan(&active); err != nil {
		return UploadSession{}, fmt.Errorf("count active uploads: %w", err)
	}
	if active >= MaxActiveUploads { return UploadSession{}, ErrUploadLimit }
	var session UploadSession
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_scene_upload_sessions(owner_user_id, world_id, status, max_bytes, expires_at)
		VALUES($1,$2,'created',$3,now()+$4::interval)
		RETURNING id::text, world_id::text, status, max_bytes, expires_at
	`, ownerID, worldID, MaxUploadBytes, UploadSessionTTL.String()).Scan(&session.ID,&session.WorldID,&session.Status,&session.MaxBytes,&session.ExpiresAt)
	if err != nil { return UploadSession{}, fmt.Errorf("insert upload session: %w", err) }
	if err := tx.Commit(); err != nil { return UploadSession{}, fmt.Errorf("commit upload session: %w", err) }
	return session, nil
}

func (s SQLUploadStore) ClaimUpload(ctx context.Context, ownerID, sessionID string) (int64, error) {
	var max int64
	err := s.DB.QueryRowContext(ctx, `
		UPDATE world_scene_upload_sessions SET status='uploading'
		WHERE id=$1 AND owner_user_id=$2 AND status='created' AND expires_at > now()
		RETURNING max_bytes
	`, sessionID, ownerID).Scan(&max)
	if errors.Is(err, sql.ErrNoRows) { return 0, ErrUploadUnavailable }
	if err != nil { return 0, fmt.Errorf("claim upload session: %w", err) }
	return max, nil
}

func (s SQLUploadStore) FinishUpload(ctx context.Context, ownerID, sessionID string, size int64, digest string) error {
	result, err := s.DB.ExecContext(ctx, `
		UPDATE world_scene_upload_sessions SET status='uploaded', content_bytes=$3,
			content_sha256=$4, uploaded_at=now()
		WHERE id=$1 AND owner_user_id=$2 AND status='uploading' AND expires_at > now()
	`, sessionID, ownerID, size, digest)
	if err != nil { return fmt.Errorf("finish upload session: %w", err) }
	n, err := result.RowsAffected()
	if err != nil { return err }
	if n != 1 { return ErrUploadUnavailable }
	return nil
}

func (s SQLUploadStore) ResetUpload(ctx context.Context, ownerID, sessionID string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE world_scene_upload_sessions SET status='created' WHERE id=$1 AND owner_user_id=$2 AND status='uploading'`, sessionID, ownerID)
	if err != nil { return fmt.Errorf("reset upload session: %w", err) }
	return nil
}

type UploadHandler struct {
	Store UploadStore
	quarantineRoot string
}

func NewUploadHandler(root string, store UploadStore) (*UploadHandler, error) {
	if store == nil { return nil, errors.New("upload store is required") }
	if strings.TrimSpace(root) == "" { return nil, errors.New("quarantine root is required") }
	abs, err := filepath.Abs(root)
	if err != nil { return nil, fmt.Errorf("resolve quarantine root: %w", err) }
	info, err := os.Lstat(abs)
	if err != nil { return nil, fmt.Errorf("stat quarantine root: %w", err) }
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 { return nil, errors.New("quarantine root must be a real directory, not a symlink") }
	return &UploadHandler{Store:store, quarantineRoot:abs}, nil
}

func (h *UploadHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/worlds/{worldID}/scene-upload-sessions", auth.Middleware(http.HandlerFunc(h.create)))
	mux.Handle("PUT /api/v1/scene-upload-sessions/{sessionID}/content", auth.Middleware(http.HandlerFunc(h.upload)))
}

func (h *UploadHandler) create(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > 0 { writeUploadError(w,http.StatusBadRequest,"unexpected_body","session creation does not accept a request body"); return }
	worldID := r.PathValue("worldID")
	if !uuidRE.MatchString(worldID) { writeUploadError(w,http.StatusBadRequest,"invalid_world_id","worldID must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeUploadError(w,http.StatusUnauthorized,"unauthorized","authentication required"); return }
	session, err := h.Store.CreateUploadSession(r.Context(),principal.UserID,worldID)
	switch {
	case errors.Is(err,ErrUploadForbidden): writeUploadError(w,http.StatusForbidden,"forbidden","only the world owner can create scene uploads")
	case errors.Is(err,ErrUploadLimit): writeUploadError(w,http.Status429TooManyRequests,"upload_limit","too many active upload sessions")
	case err != nil: writeUploadError(w,http.StatusInternalServerError,"internal_error","could not create upload session")
	default: writeUploadJSON(w,http.StatusCreated,session)
	}
}

func (h *UploadHandler) upload(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionID")
	if !uuidRE.MatchString(sessionID) { writeUploadError(w,http.StatusBadRequest,"invalid_session_id","sessionID must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeUploadError(w,http.StatusUnauthorized,"unauthorized","authentication required"); return }
	if r.ContentLength > MaxUploadBytes { writeUploadError(w,http.StatusRequestEntityTooLarge,"upload_too_large","upload exceeds the maximum package size"); return }
	max, err := h.Store.ClaimUpload(r.Context(),principal.UserID,sessionID)
	if errors.Is(err,ErrUploadUnavailable) { writeUploadError(w,http.StatusConflict,"upload_unavailable","upload session is expired, unavailable or already used"); return }
	if err != nil { writeUploadError(w,http.StatusInternalServerError,"internal_error","could not claim upload session"); return }
	if max <= 0 || max > MaxUploadBytes { _ = h.Store.ResetUpload(context.Background(),principal.UserID,sessionID); writeUploadError(w,http.StatusInternalServerError,"invalid_upload_limit","upload session has an invalid size limit"); return }

	tmp, err := os.CreateTemp(h.quarantineRoot,".incoming-*.part")
	if err != nil { _ = h.Store.ResetUpload(context.Background(),principal.UserID,sessionID); writeUploadError(w,http.StatusInternalServerError,"storage_error","could not create quarantine file"); return }
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	digest := sha256.New()
	limited := http.MaxBytesReader(w,r.Body,max)
	size, copyErr := io.Copy(io.MultiWriter(tmp,digest),io.LimitReader(limited,max+1))
	if copyErr != nil || size > max {
		_ = tmp.Close()
		_ = h.Store.ResetUpload(context.Background(),principal.UserID,sessionID)
		var maxErr *http.MaxBytesError
		if size > max || errors.As(copyErr, &maxErr) {
			writeUploadError(w,http.StatusRequestEntityTooLarge,"upload_too_large","upload exceeds the maximum package size")
		} else {
			writeUploadError(w,http.StatusBadRequest,"upload_failed","could not receive complete upload")
		}
		return
	}
	if size == 0 { _ = tmp.Close(); _ = h.Store.ResetUpload(context.Background(),principal.UserID,sessionID); writeUploadError(w,http.StatusBadRequest,"empty_upload","upload body must not be empty"); return }
	if err := tmp.Sync(); err != nil { _ = tmp.Close(); _ = h.Store.ResetUpload(context.Background(),principal.UserID,sessionID); writeUploadError(w,http.StatusInternalServerError,"storage_error","could not sync quarantine file"); return }
	if err := tmp.Close(); err != nil { _ = h.Store.ResetUpload(context.Background(),principal.UserID,sessionID); writeUploadError(w,http.StatusInternalServerError,"storage_error","could not close quarantine file"); return }
	finalPath := filepath.Join(h.quarantineRoot,sessionID+".bundle")
	if err := os.Link(tmpName,finalPath); err != nil { _ = h.Store.ResetUpload(context.Background(),principal.UserID,sessionID); writeUploadError(w,http.StatusConflict,"upload_conflict","quarantine destination already exists"); return }
	sum := hex.EncodeToString(digest.Sum(nil))
	if err := h.Store.FinishUpload(r.Context(),principal.UserID,sessionID,size,sum); err != nil {
		_ = os.Remove(finalPath)
		_ = h.Store.ResetUpload(context.Background(),principal.UserID,sessionID)
		if errors.Is(err,ErrUploadUnavailable) { writeUploadError(w,http.StatusConflict,"upload_unavailable","upload session expired before completion") } else { writeUploadError(w,http.StatusInternalServerError,"internal_error","could not finalize upload receipt") }
		return
	}
	writeUploadJSON(w,http.StatusCreated,map[string]any{"session_id":sessionID,"status":"uploaded","content_bytes":size,"content_sha256":sum})
}

func writeUploadError(w http.ResponseWriter,status int,code,message string) {
	w.Header().Set("Content-Type","application/json; charset=utf-8")
	w.WriteHeader(status)
	_,_ = fmt.Fprintf(w,`{"error":{"code":%q,"message":%q}}\n`,code,message)
}

func writeUploadJSON(w http.ResponseWriter,status int,value any) {
	w.Header().Set("Content-Type","application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = jsonNewEncoder(w).Encode(value)
}

// Small indirection keeps response serialization centralized with the API's JSON contract.
func jsonNewEncoder(w io.Writer) *json.Encoder { return json.NewEncoder(w) }

