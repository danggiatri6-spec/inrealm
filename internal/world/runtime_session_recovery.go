package world

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

const (
	checkpointMaxPosition = 1000000.0
	checkpointMaxVelocity = 10000.0
)

type WorldSessionCheckpointInput struct {
	Position [3]float64 `json:"position"`
	Rotation [4]float64 `json:"rotation"`
	Velocity [3]float64 `json:"velocity"`
	Grounded bool `json:"grounded"`
}

type WorldSessionCheckpoint struct {
	Position [3]float64 `json:"position"`
	Rotation [4]float64 `json:"rotation"`
	Velocity [3]float64 `json:"velocity"`
	Grounded bool `json:"grounded"`
	CheckpointedAt time.Time `json:"checkpointed_at"`
}

type ResumeWorldSessionResult struct {
	WorldInstanceID string `json:"world_instance_id"`
	SessionID string `json:"session_id"`
	RuntimeEpoch int64 `json:"runtime_epoch"`
	LastAckServerSequence int64 `json:"last_ack_server_sequence"`
	WSTicket string `json:"ws_ticket"`
	WSTicketExpiresAt time.Time `json:"ws_ticket_expires_at"`
	RealtimePath string `json:"realtime_path"`
	Checkpoint *WorldSessionCheckpoint `json:"checkpoint,omitempty"`
}

// RuntimeRecoveryStore is kept separate so test doubles and deployments can
// adopt recovery endpoints without weakening the existing runtime contract.
type RuntimeRecoveryStore interface {
	SaveWorldSessionCheckpoint(context.Context, string, string, WorldSessionCheckpointInput) error
	ResumeWorldSession(context.Context, string, string) (ResumeWorldSessionResult, error)
}

var ErrRuntimeInstanceUnavailable = errors.New("world runtime instance unavailable")

func normalizeCheckpoint(in WorldSessionCheckpointInput) (WorldSessionCheckpointInput, error) {
	for _, value := range in.Position {
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > checkpointMaxPosition {
			return WorldSessionCheckpointInput{}, errors.New("checkpoint position is outside supported bounds")
		}
	}
	for _, value := range in.Velocity {
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > checkpointMaxVelocity {
			return WorldSessionCheckpointInput{}, errors.New("checkpoint velocity is outside supported bounds")
		}
	}
	normSquared := 0.0
	for _, value := range in.Rotation {
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > 1 {
			return WorldSessionCheckpointInput{}, errors.New("checkpoint rotation is invalid")
		}
		normSquared += value * value
	}
	norm := math.Sqrt(normSquared)
	if norm < 0.5 || norm > 1.5 {
		return WorldSessionCheckpointInput{}, errors.New("checkpoint rotation must be a non-zero quaternion")
	}
	for i := range in.Rotation {
		in.Rotation[i] /= norm
	}
	return in, nil
}

func (s SQLStore) SaveWorldSessionCheckpoint(ctx context.Context, sessionID, userID string, input WorldSessionCheckpointInput) error {
	in, err := normalizeCheckpoint(input)
	if err != nil { return err }
	if err := s.checkRuntimeSessionAccess(ctx, sessionID, userID); err != nil { return ErrRuntimeAccess }
	result, err := s.DB.ExecContext(ctx, `
		INSERT INTO world_session_checkpoints (
			session_id, instance_id, scene_package_id, runtime_epoch,
			position_x, position_y, position_z,
			rotation_x, rotation_y, rotation_z, rotation_w,
			velocity_x, velocity_y, velocity_z, grounded, checkpointed_at
		)
		SELECT s.id, s.instance_id, i.scene_package_id, i.runtime_epoch,
			$3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, now()
		FROM world_sessions s
		JOIN world_instances i ON i.id = s.instance_id AND i.world_id = s.world_id
		WHERE s.id = $1 AND s.user_id = $2
			AND s.status = 'active' AND s.lease_expires_at > now()
			AND s.runtime_epoch = i.runtime_epoch AND i.status = 'running'
		ON CONFLICT (session_id) DO UPDATE SET
			instance_id = EXCLUDED.instance_id,
			scene_package_id = EXCLUDED.scene_package_id,
			runtime_epoch = EXCLUDED.runtime_epoch,
			position_x = EXCLUDED.position_x, position_y = EXCLUDED.position_y, position_z = EXCLUDED.position_z,
			rotation_x = EXCLUDED.rotation_x, rotation_y = EXCLUDED.rotation_y,
			rotation_z = EXCLUDED.rotation_z, rotation_w = EXCLUDED.rotation_w,
			velocity_x = EXCLUDED.velocity_x, velocity_y = EXCLUDED.velocity_y, velocity_z = EXCLUDED.velocity_z,
			grounded = EXCLUDED.grounded, checkpointed_at = now()
		`,
		sessionID, userID,
		in.Position[0], in.Position[1], in.Position[2],
		in.Rotation[0], in.Rotation[1], in.Rotation[2], in.Rotation[3],
		in.Velocity[0], in.Velocity[1], in.Velocity[2], in.Grounded)
	if err != nil { return fmt.Errorf("save world session checkpoint: %w", err) }
	rows, err := result.RowsAffected()
	if err != nil { return fmt.Errorf("check saved world session checkpoint: %w", err) }
	if rows == 1 { return nil }

	var owned bool
	if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM world_sessions WHERE id=$1 AND user_id=$2)`, sessionID, userID).Scan(&owned); err != nil {
		return fmt.Errorf("check checkpoint session ownership: %w", err)
	}
	if !owned { return ErrRuntimeAccess }
	return ErrRuntimeSessionExpired
}

func (s SQLStore) checkRuntimeSessionAccess(ctx context.Context, sessionID, userID string) error {
	var worldID, packageID string
	err := s.DB.QueryRowContext(ctx, `SELECT s.world_id::text, i.scene_package_id::text
		FROM world_sessions s
		JOIN world_instances i ON i.id = s.instance_id AND i.world_id = s.world_id
		WHERE s.id = $1 AND s.user_id = $2`, sessionID, userID).Scan(&worldID, &packageID)
	if errors.Is(err, sql.ErrNoRows) { return ErrRuntimeAccess }
	if err != nil { return fmt.Errorf("load runtime session access context: %w", err) }
	if _, err := s.Get(ctx, userID, worldID); err != nil { return ErrRuntimeAccess }
	access, err := s.GetScenePackageAccess(ctx, userID, worldID, packageID)
	if err != nil || !access.Allowed { return ErrRuntimeAccess }
	return nil
}

func (s SQLStore) ResumeWorldSession(ctx context.Context, sessionID, userID string) (ResumeWorldSessionResult, error) {
	if err := s.checkRuntimeSessionAccess(ctx, sessionID, userID); err != nil { return ResumeWorldSessionResult{}, ErrRuntimeAccess }
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return ResumeWorldSessionResult{}, fmt.Errorf("begin world session resume: %w", err) }
	defer tx.Rollback()

	var result ResumeWorldSessionResult
	var status string
	var leaseValid bool
	var instanceStatus string
	var sessionEpoch int64
	err = tx.QueryRowContext(ctx, `
		SELECT s.instance_id::text, s.id::text, i.runtime_epoch, s.runtime_epoch, s.last_ack_server_sequence, s.status,
			(s.lease_expires_at > now()), i.status
		FROM world_sessions s
		JOIN world_instances i ON i.id=s.instance_id AND i.world_id=s.world_id
		WHERE s.id=$1 AND s.user_id=$2
		FOR UPDATE OF s`, sessionID, userID).Scan(
		&result.WorldInstanceID, &result.SessionID, &result.RuntimeEpoch, &sessionEpoch, &result.LastAckServerSequence, &status, &leaseValid, &instanceStatus)
	if errors.Is(err, sql.ErrNoRows) { return ResumeWorldSessionResult{}, ErrRuntimeAccess }
	if err != nil { return ResumeWorldSessionResult{}, fmt.Errorf("load world session for resume: %w", err) }
	if status != "active" && status != "suspended" { return ResumeWorldSessionResult{}, ErrRuntimeAccess }
	if !leaseValid { return ResumeWorldSessionResult{}, ErrRuntimeSessionExpired }
	if instanceStatus != "running" { return ResumeWorldSessionResult{}, ErrRuntimeInstanceUnavailable }
	if sessionEpoch != result.RuntimeEpoch { return ResumeWorldSessionResult{}, ErrRuntimeSessionExpired }

	var rawTicket [32]byte
	if _, err := rand.Read(rawTicket[:]); err != nil { return ResumeWorldSessionResult{}, fmt.Errorf("generate resume ticket: %w", err) }
	result.WSTicket = base64.RawURLEncoding.EncodeToString(rawTicket[:])
	hash := sha256.Sum256([]byte(result.WSTicket))
	result.WSTicketExpiresAt = time.Now().UTC().Add(30 * time.Second)

	updated, err := tx.ExecContext(ctx, `
		UPDATE world_sessions SET status='active', last_seen_at=now(),
			lease_expires_at=now() + interval '90 seconds'
		WHERE id=$1 AND user_id=$2 AND status IN ('active','suspended')
			AND lease_expires_at > now()`, sessionID, userID)
	if err != nil {
		return ResumeWorldSessionResult{}, fmt.Errorf("renew resumed world session: %w", err)
	}
	if count, err := updated.RowsAffected(); err != nil {
		return ResumeWorldSessionResult{}, fmt.Errorf("check resumed session renewal: %w", err)
	} else if count != 1 {
		return ResumeWorldSessionResult{}, ErrRuntimeSessionExpired
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE world_session_tickets SET revoked_at=now()
		WHERE session_id=$1 AND consumed_at IS NULL AND revoked_at IS NULL`, sessionID); err != nil {
		return ResumeWorldSessionResult{}, fmt.Errorf("revoke previous resume tickets: %w", err)
	}
	var protocolVersion int
	var worldID string
	if err := tx.QueryRowContext(ctx, `SELECT world_id::text, protocol_version FROM world_sessions WHERE id=$1`, sessionID).Scan(&worldID, &protocolVersion); err != nil {
		return ResumeWorldSessionResult{}, fmt.Errorf("read resumed session protocol: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO world_session_tickets(token_hash,session_id,user_id,world_id,instance_id,runtime_epoch,protocol_version,expires_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		hash[:], sessionID, userID, worldID, result.WorldInstanceID, result.RuntimeEpoch, protocolVersion, result.WSTicketExpiresAt); err != nil {
		return ResumeWorldSessionResult{}, fmt.Errorf("issue resumed websocket ticket: %w", err)
	}

	var checkpoint WorldSessionCheckpoint
	err = tx.QueryRowContext(ctx, `
		SELECT position_x,position_y,position_z,rotation_x,rotation_y,rotation_z,rotation_w,
			velocity_x,velocity_y,velocity_z,grounded,checkpointed_at
		FROM world_session_checkpoints WHERE session_id=$1 AND instance_id=$2 AND runtime_epoch=$3`,
		sessionID, result.WorldInstanceID, result.RuntimeEpoch).Scan(
		&checkpoint.Position[0], &checkpoint.Position[1], &checkpoint.Position[2],
		&checkpoint.Rotation[0], &checkpoint.Rotation[1], &checkpoint.Rotation[2], &checkpoint.Rotation[3],
		&checkpoint.Velocity[0], &checkpoint.Velocity[1], &checkpoint.Velocity[2],
		&checkpoint.Grounded, &checkpoint.CheckpointedAt)
	if err == nil { result.Checkpoint = &checkpoint } else if !errors.Is(err, sql.ErrNoRows) {
		return ResumeWorldSessionResult{}, fmt.Errorf("load world session checkpoint: %w", err)
	}
	result.RealtimePath = "/api/v1/instances/" + result.WorldInstanceID + "/realtime"
	if err := tx.Commit(); err != nil { return ResumeWorldSessionResult{}, fmt.Errorf("commit world session resume: %w", err) }
	return result, nil
}

func (h RuntimeHandler) registerRecovery(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/world-sessions/{sessionID}/checkpoint", auth.Middleware(http.HandlerFunc(h.checkpointSession)))
	mux.Handle("POST /api/v1/world-sessions/{sessionID}/resume", auth.Middleware(http.HandlerFunc(h.resumeSession)))
	h.registerEventRecovery(mux, auth)
}

func (h RuntimeHandler) recoveryStore() (RuntimeRecoveryStore, bool) {
	store, ok := h.Store.(RuntimeRecoveryStore)
	return store, ok
}

func (h RuntimeHandler) checkpointSession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionID")
	if !uuidPattern.MatchString(sessionID) { writeError(w, http.StatusBadRequest, "invalid_session_id", "sessionID must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	store, ok := h.recoveryStore()
	if !ok { writeError(w, http.StatusServiceUnavailable, "runtime_recovery_unavailable", "session recovery is unavailable"); return }
	var input WorldSessionCheckpointInput
	if err := decodeJSON(w, r, &input); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
	if err := store.SaveWorldSessionCheckpoint(r.Context(), sessionID, principal.UserID, input); err != nil {
		switch {
		case errors.Is(err, ErrRuntimeAccess):
			writeError(w, http.StatusNotFound, "session_not_found", "world session was not found")
		case errors.Is(err, ErrRuntimeSessionExpired):
			writeError(w, http.StatusConflict, "session_expired", "world session lease is no longer active")
		default:
			writeError(w, http.StatusBadRequest, "invalid_checkpoint", err.Error())
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h RuntimeHandler) resumeSession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionID")
	if !uuidPattern.MatchString(sessionID) { writeError(w, http.StatusBadRequest, "invalid_session_id", "sessionID must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	store, ok := h.recoveryStore()
	if !ok { writeError(w, http.StatusServiceUnavailable, "runtime_recovery_unavailable", "session recovery is unavailable"); return }
	result, err := store.ResumeWorldSession(r.Context(), sessionID, principal.UserID)
	switch {
	case errors.Is(err, ErrRuntimeAccess):
		writeError(w, http.StatusNotFound, "session_not_found", "resumable world session was not found")
	case errors.Is(err, ErrRuntimeSessionExpired):
		writeError(w, http.StatusConflict, "session_expired", "world session lease has expired")
	case errors.Is(err, ErrRuntimeInstanceUnavailable):
		writeError(w, http.StatusConflict, "instance_unavailable", "world instance is not running")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "runtime_resume_failed", "could not resume world session")
	default:
		writeJSON(w, http.StatusOK, result)
	}
}
