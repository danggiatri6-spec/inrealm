package world

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

const (
	runtimeEventReplayDefaultLimit = 100
	runtimeEventReplayMaxLimit     = 500
)

var ErrRuntimeAckAhead = errors.New("runtime acknowledgement is ahead of the instance event sequence")
var ErrRuntimeReplayGap = errors.New("runtime event history no longer covers the requested sequence")

type RuntimeEventRecoveryStore interface {
	AcknowledgeRuntimeEvents(context.Context, string, string, int64) (int64, error)
	ReplayRuntimeEvents(context.Context, string, string, int64, int) (RuntimeEventReplay, error)
}

type RuntimeReplayEvent struct {
	Sequence    int64           `json:"sequence"`
	EventID     string          `json:"event_id"`
	EventType   string          `json:"event_type"`
	ActorUserID string          `json:"actor_user_id,omitempty"`
	EntityID    string          `json:"entity_id,omitempty"`
	Payload     json.RawMessage `json:"payload"`
	CreatedAt   time.Time       `json:"created_at"`
}

type RuntimeEventReplay struct {
	WorldInstanceID  string              `json:"world_instance_id"`
	AfterSequence    int64               `json:"after_sequence"`
	LatestSequence   int64               `json:"latest_sequence"`
	OldestSequence   int64               `json:"oldest_sequence,omitempty"`
	NextAfterSequence int64              `json:"next_after_sequence"`
	HasMore          bool                `json:"has_more"`
	SnapshotRequired bool                `json:"snapshot_required"`
	SnapshotAvailable bool               `json:"snapshot_available"`
	SnapshotThroughSequence int64        `json:"snapshot_through_sequence,omitempty"`
	Events           []RuntimeReplayEvent `json:"events"`
}

func (s SQLStore) AcknowledgeRuntimeEvents(ctx context.Context, sessionID, userID string, sequence int64) (int64, error) {
	if sequence < 0 {
		return 0, errors.New("acknowledged sequence must not be negative")
	}
	if err := s.checkRuntimeSessionAccess(ctx, sessionID, userID); err != nil {
		return 0, ErrRuntimeAccess
	}
	var acknowledged int64
	err := s.DB.QueryRowContext(ctx, `
		UPDATE world_sessions s
		SET last_ack_server_sequence = GREATEST(s.last_ack_server_sequence, $3)
		FROM world_instances i
		WHERE s.id = $1 AND s.user_id = $2 AND s.instance_id = i.id
		  AND s.status = 'active' AND s.lease_expires_at > now()
		  AND s.runtime_epoch = i.runtime_epoch AND i.status = 'running' AND $3 <= i.last_event_sequence
		RETURNING s.last_ack_server_sequence
	`, sessionID, userID, sequence).Scan(&acknowledged)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		var latest int64
		if checkErr := s.DB.QueryRowContext(ctx, `
			SELECT EXISTS(SELECT 1 FROM world_sessions s JOIN world_instances i ON i.id=s.instance_id
				WHERE s.id=$1 AND s.user_id=$2 AND s.status='active' AND s.lease_expires_at>now()
				  AND s.runtime_epoch=i.runtime_epoch AND i.status='running'), COALESCE((SELECT i.last_event_sequence FROM world_sessions s
				JOIN world_instances i ON i.id=s.instance_id WHERE s.id=$1 AND s.user_id=$2),0)
		`, sessionID, userID).Scan(&exists, &latest); checkErr != nil {
			return 0, fmt.Errorf("check runtime acknowledgement: %w", checkErr)
		}
		if !exists { return 0, ErrRuntimeSessionExpired }
		if sequence > latest { return 0, ErrRuntimeAckAhead }
		return 0, ErrRuntimeSessionExpired
	}
	if err != nil { return 0, fmt.Errorf("persist runtime event acknowledgement: %w", err) }
	return acknowledged, nil
}

func (s SQLStore) ReplayRuntimeEvents(ctx context.Context, sessionID, userID string, after int64, limit int) (RuntimeEventReplay, error) {
	if after < 0 { return RuntimeEventReplay{}, errors.New("after_sequence must not be negative") }
	if limit < 1 || limit > runtimeEventReplayMaxLimit { return RuntimeEventReplay{}, errors.New("limit is outside supported bounds") }
	if err := s.checkRuntimeSessionAccess(ctx, sessionID, userID); err != nil { return RuntimeEventReplay{}, ErrRuntimeAccess }
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil { return RuntimeEventReplay{}, fmt.Errorf("begin consistent runtime replay: %w", err) }
	defer tx.Rollback()

	var result RuntimeEventReplay
	err = tx.QueryRowContext(ctx, `
		SELECT i.id::text, i.last_event_sequence
		FROM world_sessions s JOIN world_instances i ON i.id=s.instance_id
		WHERE s.id=$1 AND s.user_id=$2 AND s.status='active'
		  AND s.lease_expires_at>now() AND s.runtime_epoch=i.runtime_epoch AND i.status='running'
	`, sessionID, userID).Scan(&result.WorldInstanceID, &result.LatestSequence)
	if errors.Is(err, sql.ErrNoRows) { return RuntimeEventReplay{}, ErrRuntimeSessionExpired }
	if err != nil { return RuntimeEventReplay{}, fmt.Errorf("load runtime replay bounds: %w", err) }
	result.AfterSequence = after
	result.NextAfterSequence = after
	result.Events = make([]RuntimeReplayEvent, 0, limit)

	if after > result.LatestSequence { return RuntimeEventReplay{}, ErrRuntimeAckAhead }
	var oldest sql.NullInt64
	var retainedCount int64
	if err := tx.QueryRowContext(ctx, `
		SELECT MIN(sequence), COUNT(*)
		FROM world_instance_events
		WHERE instance_id=$1 AND sequence>$2 AND sequence<=$3
	`, result.WorldInstanceID, after, result.LatestSequence).Scan(&oldest, &retainedCount); err != nil {
		return RuntimeEventReplay{}, fmt.Errorf("load retained runtime event bounds: %w", err)
	}
	if result.LatestSequence > after && (!oldest.Valid || oldest.Int64 != after+1 || retainedCount != result.LatestSequence-after) {
		result.SnapshotRequired = true
		if oldest.Valid { result.OldestSequence = oldest.Int64 }
		type recoverySnapshotCandidate struct {
			sequence int64
			formatVersion int
			payload string
			checksum string
		}
		snapshotRows, err := tx.QueryContext(ctx, `
			SELECT through_sequence, snapshot_format_version, snapshot_payload::text, payload_sha256
			FROM world_instance_snapshots
			WHERE instance_id=$1 AND through_sequence >= $2 AND through_sequence <= $3
			ORDER BY through_sequence DESC
		`, result.WorldInstanceID, after, result.LatestSequence)
		if err != nil { return RuntimeEventReplay{}, fmt.Errorf("find runtime recovery snapshots: %w", err) }
		candidates := make([]recoverySnapshotCandidate, 0, 3)
		for snapshotRows.Next() {
			var candidate recoverySnapshotCandidate
			if err := snapshotRows.Scan(&candidate.sequence, &candidate.formatVersion, &candidate.payload, &candidate.checksum); err != nil {
				_ = snapshotRows.Close()
				return RuntimeEventReplay{}, fmt.Errorf("scan runtime recovery snapshot: %w", err)
			}
			candidates = append(candidates, candidate)
		}
		if err := snapshotRows.Err(); err != nil { _ = snapshotRows.Close(); return RuntimeEventReplay{}, fmt.Errorf("iterate runtime recovery snapshots: %w", err) }
		if err := snapshotRows.Close(); err != nil { return RuntimeEventReplay{}, fmt.Errorf("close runtime recovery snapshots: %w", err) }
		for _, candidate := range candidates {
			// A snapshot is advertised as usable only after verifying the same
			// canonical JSONB bytes that the snapshot endpoint returns.
			sum := sha256.Sum256([]byte(candidate.payload))
			if hex.EncodeToString(sum[:]) != candidate.checksum ||
				!runtimeSnapshotIntegrity([]byte(candidate.payload), candidate.formatVersion, result.WorldInstanceID, candidate.sequence) {
				continue
			}
			var postSnapshotCount int64
			if err := tx.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM world_instance_events
				WHERE instance_id=$1 AND sequence>$2 AND sequence<=$3
			`, result.WorldInstanceID, candidate.sequence, result.LatestSequence).Scan(&postSnapshotCount); err != nil {
				return RuntimeEventReplay{}, fmt.Errorf("verify events after runtime snapshot: %w", err)
			}
			if postSnapshotCount == result.LatestSequence-candidate.sequence {
				result.SnapshotAvailable = true
				result.SnapshotThroughSequence = candidate.sequence
				break
			}
		}
		return result, nil
	}
	if oldest.Valid { result.OldestSequence = oldest.Int64 }

	rows, err := tx.QueryContext(ctx, `
		SELECT sequence, event_id::text, event_type, COALESCE(actor_user_id::text,''),
		       COALESCE(entity_id::text,''), payload, created_at
		FROM world_instance_events
		WHERE instance_id=$1 AND sequence>$2
		ORDER BY sequence
		LIMIT $3
	`, result.WorldInstanceID, after, limit+1)
	if err != nil { return RuntimeEventReplay{}, fmt.Errorf("query runtime event replay: %w", err) }
	defer rows.Close()
	for rows.Next() {
		var event RuntimeReplayEvent
		if err := rows.Scan(&event.Sequence, &event.EventID, &event.EventType, &event.ActorUserID,
			&event.EntityID, &event.Payload, &event.CreatedAt); err != nil {
			return RuntimeEventReplay{}, fmt.Errorf("scan runtime replay event: %w", err)
		}
		if len(result.Events) == limit { result.HasMore = true; break }
		result.Events = append(result.Events, event)
		result.NextAfterSequence = event.Sequence
	}
	if err := rows.Err(); err != nil { return RuntimeEventReplay{}, fmt.Errorf("iterate runtime replay events: %w", err) }
	return result, nil
}

func (h RuntimeHandler) registerEventRecovery(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/world-sessions/{sessionID}/ack", auth.Middleware(http.HandlerFunc(h.acknowledgeRuntimeEvents)))
	mux.Handle("GET /api/v1/world-sessions/{sessionID}/events", auth.Middleware(http.HandlerFunc(h.replayRuntimeEvents)))
}

func (h RuntimeHandler) eventRecoveryStore() (RuntimeEventRecoveryStore, bool) {
	store, ok := h.Store.(RuntimeEventRecoveryStore)
	return store, ok
}

func (h RuntimeHandler) acknowledgeRuntimeEvents(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionID")
	if !uuidPattern.MatchString(sessionID) { writeError(w, http.StatusBadRequest, "invalid_session_id", "sessionID must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	store, ok := h.eventRecoveryStore()
	if !ok { writeError(w, http.StatusServiceUnavailable, "runtime_recovery_unavailable", "event recovery is unavailable"); return }
	var input struct { Sequence int64 `json:"sequence"` }
	if err := decodeJSON(w, r, &input); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
	sequence, err := store.AcknowledgeRuntimeEvents(r.Context(), sessionID, principal.UserID, input.Sequence)
	switch {
	case errors.Is(err, ErrRuntimeAccess): writeError(w, http.StatusNotFound, "session_not_found", "world session was not found")
	case errors.Is(err, ErrRuntimeSessionExpired): writeError(w, http.StatusConflict, "session_expired", "world session lease is no longer active")
	case errors.Is(err, ErrRuntimeAckAhead): writeError(w, http.StatusConflict, "ack_ahead", "acknowledged sequence is ahead of the instance event log")
	case err != nil: writeError(w, http.StatusInternalServerError, "ack_failed", "could not persist event acknowledgement")
	default: writeJSON(w, http.StatusOK, map[string]int64{"last_ack_server_sequence": sequence})
	}
}

func (h RuntimeHandler) replayRuntimeEvents(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionID")
	if !uuidPattern.MatchString(sessionID) { writeError(w, http.StatusBadRequest, "invalid_session_id", "sessionID must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	store, ok := h.eventRecoveryStore()
	if !ok { writeError(w, http.StatusServiceUnavailable, "runtime_recovery_unavailable", "event recovery is unavailable"); return }
	after := int64(0)
	if raw := r.URL.Query().Get("after_sequence"); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 { writeError(w, http.StatusBadRequest, "invalid_after_sequence", "after_sequence must be a non-negative integer"); return }
		after = value
	}
	limit := runtimeEventReplayDefaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > runtimeEventReplayMaxLimit { writeError(w, http.StatusBadRequest, "invalid_limit", "limit must be between 1 and 500"); return }
		limit = value
	}
	result, err := store.ReplayRuntimeEvents(r.Context(), sessionID, principal.UserID, after, limit)
	switch {
	case errors.Is(err, ErrRuntimeAccess): writeError(w, http.StatusNotFound, "session_not_found", "world session was not found")
	case errors.Is(err, ErrRuntimeSessionExpired): writeError(w, http.StatusConflict, "session_expired", "world session lease is no longer active")
	case errors.Is(err, ErrRuntimeAckAhead): writeError(w, http.StatusConflict, "after_sequence_ahead", "after_sequence is ahead of the instance event log")
	case err != nil: writeError(w, http.StatusInternalServerError, "replay_failed", "could not replay world events")
	default: writeJSON(w, http.StatusOK, result)
	}
}
