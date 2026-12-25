package world

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type ResumeWorldSessionResult struct {
	WorldInstanceID string `json:"world_instance_id"`
	SessionID string `json:"session_id"`
	RuntimeEpoch int64 `json:"runtime_epoch"`
	LastAckServerSequence int64 `json:"last_ack_server_sequence"`
	WSTicket string `json:"ws_ticket"`
	WSTicketExpiresAt time.Time `json:"ws_ticket_expires_at"`
	RealtimePath string `json:"realtime_path"`
}

// RuntimeRecoveryStore is kept separate so test doubles and deployments can
// adopt recovery endpoints without weakening the existing runtime contract.
type RuntimeRecoveryStore interface {
	ResumeWorldSession(context.Context, string, string) (ResumeWorldSessionResult, error)
}

var ErrRuntimeInstanceUnavailable = errors.New("world runtime instance unavailable")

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

	result.RealtimePath = "/api/v1/instances/" + result.WorldInstanceID + "/realtime"
	if err := tx.Commit(); err != nil { return ResumeWorldSessionResult{}, fmt.Errorf("commit world session resume: %w", err) }
	return result, nil
}

func (h RuntimeHandler) registerRecovery(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/world-sessions/{sessionID}/resume", auth.Middleware(http.HandlerFunc(h.resumeSession)))
	h.registerEventRecovery(mux, auth)
}

func (h RuntimeHandler) recoveryStore() (RuntimeRecoveryStore, bool) {
	store, ok := h.Store.(RuntimeRecoveryStore)
	return store, ok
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
