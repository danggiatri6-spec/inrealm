package world

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
	"github.com/gorilla/websocket"
)

const (
	runtimeProtocolVersion = 1
	remotePresenceLease = 90 * time.Second
	remotePresenceTombstoneTTL = 5 * time.Minute
	minAvatarStateInterval = 50 * time.Millisecond
)

type EnterWorldInput struct {
	ScenePackageID string `json:"scene_package_id"`
	RoomKey string `json:"room_key"`
	ClientBuild string `json:"client_build"`
	ProtocolVersion int `json:"protocol_version"`
}

type EnterWorldResult struct {
	WorldInstanceID string `json:"world_instance_id"`
	SessionID string `json:"session_id"`
	RuntimeEpoch int64 `json:"runtime_epoch"`
	LastAckServerSequence int64 `json:"last_ack_server_sequence"`
	WSTicket string `json:"ws_ticket"`
	WSTicketExpiresAt time.Time `json:"ws_ticket_expires_at"`
	RealtimePath string `json:"realtime_path"`
}

type PresencePrincipal struct {
	WorldInstanceID string
	SessionID string
	UserID string
	RuntimeEpoch int64
}

type RuntimeStore interface {
	EnterWorld(context.Context, string, string, EnterWorldInput) (EnterWorldResult, error)
	ConsumeWorldSessionTicket(context.Context, string, string) (PresencePrincipal, error)
	RenewWorldSession(context.Context, PresencePrincipal) error
	LeaveWorldSession(context.Context, string, string) error
}

var (
	ErrRuntimeAccess = errors.New("world runtime access denied")
	ErrRuntimeTicket = errors.New("invalid or expired world session ticket")
	ErrRuntimeProtocol = errors.New("unsupported runtime protocol")
	ErrRuntimeSessionExpired = errors.New("world session lease expired")
)

func (s SQLStore) EnterWorld(ctx context.Context, userID, worldID string, in EnterWorldInput) (EnterWorldResult, error) {
	if _, err := s.Get(ctx, userID, worldID); err != nil { return EnterWorldResult{}, ErrRuntimeAccess }
	access, err := s.GetScenePackageAccess(ctx, userID, worldID, in.ScenePackageID)
	if err != nil || !access.Allowed { return EnterWorldResult{}, ErrRuntimeAccess }
	in.RoomKey = strings.TrimSpace(in.RoomKey)
	if in.RoomKey == "" { in.RoomKey = "main" }
	if len(in.RoomKey) > 64 { return EnterWorldResult{}, errors.New("room_key exceeds 64 characters") }
	for _, c := range in.RoomKey {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return EnterWorldResult{}, errors.New("room_key must use lowercase letters, digits, underscore or hyphen")
		}
	}
	if in.ProtocolVersion == 0 { in.ProtocolVersion = runtimeProtocolVersion }
	if in.ProtocolVersion != runtimeProtocolVersion { return EnterWorldResult{}, ErrRuntimeProtocol }
	if len(in.ClientBuild) > 100 { return EnterWorldResult{}, errors.New("client_build exceeds 100 characters") }

	var rawTicket [32]byte
	if _, err := rand.Read(rawTicket[:]); err != nil { return EnterWorldResult{}, fmt.Errorf("generate websocket ticket: %w", err) }
	ticket := base64.RawURLEncoding.EncodeToString(rawTicket[:])
	hash := sha256.Sum256([]byte(ticket))

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return EnterWorldResult{}, fmt.Errorf("begin world enter: %w", err) }
	defer tx.Rollback()

	var packageExists bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM world_scene_packages p
			JOIN worlds w ON w.id = p.world_id
			WHERE p.id = $1 AND p.world_id = $2
			  AND p.status = 'published' AND w.lifecycle_state = 'active'
		)`,
		in.ScenePackageID, worldID).Scan(&packageExists); err != nil {
		return EnterWorldResult{}, fmt.Errorf("check scene package: %w", err)
	}
	if !packageExists { return EnterWorldResult{}, ErrRuntimeAccess }

	var instanceID string
	var epoch int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_instances(world_id, scene_package_id, room_key, status)
		VALUES($1, $2, $3, 'running')
		ON CONFLICT(world_id, scene_package_id, room_key)
		DO UPDATE SET last_activity_at = now(), updated_at = now(),
			status = CASE WHEN world_instances.status = 'sleeping' THEN 'running' ELSE world_instances.status END,
			runtime_epoch = CASE WHEN world_instances.status = 'sleeping'
				THEN world_instances.runtime_epoch + 1 ELSE world_instances.runtime_epoch END,
			runtime_owner_id = CASE WHEN world_instances.status = 'sleeping'
				THEN NULL ELSE world_instances.runtime_owner_id END,
			runtime_lease_expires_at = CASE WHEN world_instances.status = 'sleeping'
				THEN NULL ELSE world_instances.runtime_lease_expires_at END
		RETURNING id::text, runtime_epoch`, worldID, in.ScenePackageID, in.RoomKey).Scan(&instanceID, &epoch)
	if err != nil { return EnterWorldResult{}, fmt.Errorf("resolve world instance: %w", err) }
	// A new runtime generation invalidates old live sessions and unconsumed tickets.
	// Durable instance state and event history are intentionally preserved.
	if _, err := tx.ExecContext(ctx, `UPDATE world_sessions SET status='revoked', last_seen_at=now()
		WHERE instance_id=$1 AND runtime_epoch<>$2 AND status IN ('active','suspended')`, instanceID, epoch); err != nil {
		return EnterWorldResult{}, fmt.Errorf("revoke stale runtime sessions: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE world_session_tickets SET revoked_at=now()
		WHERE instance_id=$1 AND runtime_epoch<>$2 AND consumed_at IS NULL AND revoked_at IS NULL`, instanceID, epoch); err != nil {
		return EnterWorldResult{}, fmt.Errorf("revoke stale runtime tickets: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO world_instance_audio_state(instance_id) VALUES($1) ON CONFLICT (instance_id) DO NOTHING`, instanceID); err != nil { return EnterWorldResult{}, fmt.Errorf("initialize room audio state: %w", err) }

	var result EnterWorldResult
	var sessionID string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_sessions(world_id, instance_id, user_id, runtime_epoch, status, lease_expires_at, protocol_version, client_build)
		VALUES($1, $2, $3, $4, 'active', now() + interval '90 seconds', $5, $6)
		ON CONFLICT(instance_id, user_id) WHERE status IN ('active', 'suspended')
		DO UPDATE SET status = 'active', last_seen_at = now(),
			lease_expires_at = now() + interval '90 seconds', runtime_epoch = EXCLUDED.runtime_epoch,
			protocol_version = EXCLUDED.protocol_version, client_build = EXCLUDED.client_build
		RETURNING id::text, last_ack_server_sequence`, worldID, instanceID, userID, epoch, in.ProtocolVersion, in.ClientBuild).Scan(&sessionID, &result.LastAckServerSequence)
	if err != nil { return EnterWorldResult{}, fmt.Errorf("create world session: %w", err) }

	expiresAt := time.Now().UTC().Add(30 * time.Second)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO world_session_tickets(token_hash, session_id, user_id, world_id, instance_id, runtime_epoch, protocol_version, expires_at)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8)`, hash[:], sessionID, userID, worldID, instanceID, epoch, in.ProtocolVersion, expiresAt); err != nil {
		return EnterWorldResult{}, fmt.Errorf("create websocket ticket: %w", err)
	}
	if err := tx.Commit(); err != nil { return EnterWorldResult{}, fmt.Errorf("commit world enter: %w", err) }
	return EnterWorldResult{
		WorldInstanceID: instanceID, SessionID: sessionID, RuntimeEpoch: epoch,
		LastAckServerSequence: result.LastAckServerSequence,
		WSTicket: ticket, WSTicketExpiresAt: expiresAt,
		RealtimePath: "/api/v1/instances/" + instanceID + "/realtime",
	}, nil
}

func (s SQLStore) LeaveWorldSession(ctx context.Context, sessionID, userID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return fmt.Errorf("begin world session leave: %w", err) }
	defer tx.Rollback()

	var ownerID, status string
	err = tx.QueryRowContext(ctx, `SELECT user_id::text, status FROM world_sessions WHERE id = $1 FOR UPDATE`, sessionID).Scan(&ownerID, &status)
	if errors.Is(err, sql.ErrNoRows) { return ErrRuntimeAccess }
	if err != nil { return fmt.Errorf("load world session for leave: %w", err) }
	if ownerID != userID { return ErrRuntimeAccess }
	if status == "left" { return tx.Commit() }
	if status != "active" && status != "suspended" { return ErrRuntimeAccess }

	result, err := tx.ExecContext(ctx, `UPDATE world_sessions SET status = 'left', last_seen_at = now() WHERE id = $1 AND user_id = $2`, sessionID, userID)
	if err != nil { return fmt.Errorf("mark world session left: %w", err) }
	if count, err := result.RowsAffected(); err != nil { return fmt.Errorf("check world session leave: %w", err) } else if count != 1 {
		return ErrRuntimeAccess
	}
	if _, err := tx.ExecContext(ctx, `UPDATE world_session_tickets SET revoked_at = now() WHERE session_id = $1 AND consumed_at IS NULL AND revoked_at IS NULL`, sessionID); err != nil {
		return fmt.Errorf("revoke outstanding world session tickets: %w", err)
	}
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit world session leave: %w", err) }
	return nil
}

func (s SQLStore) RenewWorldSession(ctx context.Context, principal PresencePrincipal) error {
	if err := s.checkRuntimeSessionAccess(ctx, principal.SessionID, principal.UserID); err != nil { return ErrRuntimeAccess }
	result, err := s.DB.ExecContext(ctx, `UPDATE world_sessions s
		SET last_seen_at = now(), lease_expires_at = now() + interval '90 seconds'
		FROM world_instances i
		WHERE s.id = $1 AND s.instance_id = $2 AND s.user_id = $3
		  AND s.runtime_epoch = $4 AND s.runtime_epoch = i.runtime_epoch AND i.id = s.instance_id
		  AND i.status = 'running' AND s.status = 'active' AND s.lease_expires_at > now()`,
		principal.SessionID, principal.WorldInstanceID, principal.UserID, principal.RuntimeEpoch)
	if err != nil { return fmt.Errorf("renew world session: %w", err) }
	count, err := result.RowsAffected()
	if err != nil { return fmt.Errorf("read renewed world session count: %w", err) }
	if count != 1 { return ErrRuntimeSessionExpired }
	return nil
}

func (s SQLStore) ConsumeWorldSessionTicket(ctx context.Context, token, expectedInstanceID string) (PresencePrincipal, error) {
	if token == "" || len(token) > 128 { return PresencePrincipal{}, ErrRuntimeTicket }
	hash := sha256.Sum256([]byte(token))
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return PresencePrincipal{}, err }
	defer tx.Rollback()
	var p PresencePrincipal
	err = tx.QueryRowContext(ctx, `
		UPDATE world_session_tickets t
		SET consumed_at = now()
		FROM world_sessions s, world_instances i
		WHERE t.token_hash = $1 AND t.instance_id = $2 AND t.consumed_at IS NULL AND t.revoked_at IS NULL
		  AND t.expires_at > now() AND s.id = t.session_id AND s.status = 'active'
		  AND s.lease_expires_at > now() AND i.id=t.instance_id AND i.status='running'
		  AND t.runtime_epoch=i.runtime_epoch AND s.runtime_epoch=i.runtime_epoch
		RETURNING t.instance_id::text, t.session_id::text, t.user_id::text, i.runtime_epoch`, hash[:], expectedInstanceID).Scan(
		&p.WorldInstanceID, &p.SessionID, &p.UserID, &p.RuntimeEpoch)
	if errors.Is(err, sql.ErrNoRows) { return PresencePrincipal{}, ErrRuntimeTicket }
	if err != nil { return PresencePrincipal{}, fmt.Errorf("consume websocket ticket: %w", err) }
	renewed, err := tx.ExecContext(ctx, `UPDATE world_sessions s SET last_seen_at = now(),
		lease_expires_at = now() + interval '90 seconds'
		FROM world_instances i
		WHERE s.id = $1 AND s.instance_id = $2 AND s.user_id = $3
		  AND s.runtime_epoch = $4 AND s.runtime_epoch = i.runtime_epoch AND i.id = s.instance_id
		  AND i.status = 'running' AND s.status = 'active' AND s.lease_expires_at > now()`,
		p.SessionID, p.WorldInstanceID, p.UserID, p.RuntimeEpoch)
	if err != nil { return PresencePrincipal{}, fmt.Errorf("renew world session: %w", err) }
	if count, err := renewed.RowsAffected(); err != nil { return PresencePrincipal{}, err } else if count != 1 { return PresencePrincipal{}, ErrRuntimeTicket }
	if err := tx.Commit(); err != nil { return PresencePrincipal{}, err }
	return p, nil
}

type PresenceEvent struct {
	ProtocolVersion int `json:"protocol_version"`
	Type string `json:"type"`
	WorldInstanceID string `json:"world_instance_id"`
	SessionID string `json:"session_id"`
	UserID string `json:"user_id"`
	At time.Time `json:"at"`
	Sequence int64 `json:"sequence,omitempty"`
	EntityID string `json:"entity_id,omitempty"`
	Revision int64 `json:"revision,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	OriginNodeID string `json:"origin_node_id,omitempty"`
	TargetNodeID string `json:"target_node_id,omitempty"`
}

type presenceClient struct {
	principal PresencePrincipal
	conn *websocket.Conn
	joinedAt time.Time
	lastSeenAt time.Time
	writeMu sync.Mutex
}

type AvatarStateInput struct {
	ProtocolVersion int       `json:"protocol_version"`
	Type            string    `json:"type"`
	Sequence        uint64    `json:"sequence"`
	Position        [3]float64 `json:"position"`
	Rotation        [4]float64 `json:"rotation"`
	MotionState     string    `json:"motion_state"`
	Grounded        bool      `json:"grounded"`
}

const (
	maxAvatarCoordinate = 1000000.0
	maxAvatarSpeed      = 12.0
	avatarMoveAllowance = 0.35
)

func validateAvatarState(in AvatarStateInput, principal PresencePrincipal, lastSequence uint64,
	lastPosition [3]float64, hasLastPosition bool, lastAccepted time.Time, now time.Time) (PresenceEvent, bool) {
	if in.ProtocolVersion != runtimeProtocolVersion || in.Type != "avatar.state" ||
		in.Sequence == 0 || in.Sequence <= lastSequence || in.Sequence > uint64(1<<63-1) {
		return PresenceEvent{}, false
	}
	for _, value := range in.Position {
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > maxAvatarCoordinate {
			return PresenceEvent{}, false
		}
	}
	for _, value := range in.Rotation {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return PresenceEvent{}, false
		}
	}
	rotationNorm := math.Sqrt(in.Rotation[0]*in.Rotation[0] + in.Rotation[1]*in.Rotation[1] +
		in.Rotation[2]*in.Rotation[2] + in.Rotation[3]*in.Rotation[3])
	if rotationNorm < 0.5 || rotationNorm > 1.5 {
		return PresenceEvent{}, false
	}
	switch in.MotionState {
	case "idle", "walk", "run", "jump", "fall", "land", "fly":
	default:
		return PresenceEvent{}, false
	}
	if hasLastPosition {
		elapsed := now.Sub(lastAccepted).Seconds()
		if now.Sub(lastAccepted) < minAvatarStateInterval {
			return PresenceEvent{}, false
		}
		dx := in.Position[0] - lastPosition[0]
		dy := in.Position[1] - lastPosition[1]
		dz := in.Position[2] - lastPosition[2]
		distance := math.Sqrt(dx*dx + dy*dy + dz*dz)
		if elapsed > 0.25 { elapsed = 0.25 }
		if distance > maxAvatarSpeed*elapsed+avatarMoveAllowance {
			return PresenceEvent{}, false
		}
	}
	for i := range in.Rotation {
		in.Rotation[i] /= rotationNorm
	}
	payload, err := json.Marshal(map[string]any{
		"position": in.Position, "rotation": in.Rotation,
		"motion_state": in.MotionState, "grounded": in.Grounded,
	})
	if err != nil {
		return PresenceEvent{}, false
	}
	return PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion,
		Type: "avatar.state",
		WorldInstanceID: principal.WorldInstanceID,
		SessionID: principal.SessionID,
		UserID: principal.UserID,
		At: now.UTC(),
		Sequence: int64(in.Sequence),
		Payload: payload,
	}, true
}

func (c *presenceClient) send(event PresenceEvent) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(5*time.Second))
	return c.conn.WriteJSON(event)
}

type PresenceHub struct {
	mu sync.Mutex
	instances map[string]map[string]*presenceClient
	avatarStates map[string]map[string]PresenceEvent
	presenceEvents map[string]map[string]PresenceEvent
	durableDispatch bool
}

func NewPresenceHub() *PresenceHub {
	return &PresenceHub{
		instances: make(map[string]map[string]*presenceClient),
		avatarStates: make(map[string]map[string]PresenceEvent),
		presenceEvents: make(map[string]map[string]PresenceEvent),
	}
}

func (h *PresenceHub) join(c *presenceClient) {
	h.mu.Lock()
	members := h.instances[c.principal.WorldInstanceID]
	if members == nil { members = make(map[string]*presenceClient); h.instances[c.principal.WorldInstanceID] = members }
	existing := make([]PresenceEvent, 0, len(members)+len(h.presenceEvents[c.principal.WorldInstanceID]))
	existingSessions := make(map[string]struct{}, len(members))
	for _, member := range members {
		lastSeen := member.lastSeenAt
		if lastSeen.IsZero() { lastSeen = member.joinedAt }
		existing = append(existing, PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"presence.joined", WorldInstanceID:c.principal.WorldInstanceID, SessionID:member.principal.SessionID, UserID:member.principal.UserID, At:lastSeen})
		existingSessions[member.principal.SessionID] = struct{}{}
	}
	for sessionID, event := range h.presenceEvents[c.principal.WorldInstanceID] {
		if event.Type != "presence.joined" { continue }
		if _, alreadyIncluded := existingSessions[sessionID]; alreadyIncluded { continue }
		existing = append(existing, event)
	}
	states := make([]PresenceEvent, 0, len(h.avatarStates[c.principal.WorldInstanceID]))
	for _, state := range h.avatarStates[c.principal.WorldInstanceID] { states = append(states, state) }
	if c.joinedAt.IsZero() { c.joinedAt = time.Now().UTC() }
	if c.lastSeenAt.IsZero() { c.lastSeenAt = c.joinedAt }
	previous := members[c.principal.SessionID]
	members[c.principal.SessionID] = c
	h.mu.Unlock()
	if previous != nil && previous != c { _ = previous.conn.Close() }
	for _, member := range existing { _ = c.send(member) }
	for _, state := range states { _ = c.send(state) }
	h.broadcast(PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"presence.joined", WorldInstanceID:c.principal.WorldInstanceID, SessionID:c.principal.SessionID, UserID:c.principal.UserID, At:c.joinedAt})
}

func (h *PresenceHub) leave(c *presenceClient) bool {
	h.mu.Lock()
	members := h.instances[c.principal.WorldInstanceID]
	removed := false
	if members != nil && members[c.principal.SessionID] == c {
		delete(members, c.principal.SessionID)
		if states := h.avatarStates[c.principal.WorldInstanceID]; states != nil {
			delete(states, c.principal.SessionID)
			if len(states) == 0 { delete(h.avatarStates, c.principal.WorldInstanceID) }
		}
		removed = true
		if len(members) == 0 { delete(h.instances, c.principal.WorldInstanceID) }
	}
	h.mu.Unlock()
	if removed {
		h.broadcast(PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"presence.left", WorldInstanceID:c.principal.WorldInstanceID, SessionID:c.principal.SessionID, UserID:c.principal.UserID, At:time.Now().UTC()})
	}
	return removed
}

// touchLocalSession advances the process-local lease timestamp for a live
// WebSocket. It is intentionally separate from the durable session lease.
func (h *PresenceHub) touchLocalSession(sessionID string, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, members := range h.instances {
		if client := members[sessionID]; client != nil {
			client.lastSeenAt = at
			return
		}
	}
}

// expireRemotePresence removes remote members whose last transient heartbeat
// is older than the WebSocket lease. A leave event is broadcast locally so
// connected Viewers do not retain avatars from a crashed backend node.
func (h *PresenceHub) expireRemotePresence(now time.Time) {
	var expired []PresenceEvent
	h.mu.Lock()
	for instanceID, bySession := range h.presenceEvents {
		for sessionID, event := range bySession {
			if event.Type == "presence.left" {
				if now.Sub(event.At) > remotePresenceTombstoneTTL { delete(bySession, sessionID) }
				continue
			}
			if (event.Type == "presence.joined" || event.Type == "presence.heartbeat") && now.Sub(event.At) > remotePresenceLease {
				left := PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"presence.left", WorldInstanceID:instanceID, SessionID:sessionID, UserID:event.UserID, At:now.UTC()}
				bySession[sessionID] = left
				if states := h.avatarStates[instanceID]; states != nil {
					delete(states, sessionID)
					if len(states) == 0 { delete(h.avatarStates, instanceID) }
				}
				expired = append(expired, left)
			}
		}
		if len(bySession) == 0 { delete(h.presenceEvents, instanceID) }
	}
	h.mu.Unlock()
	for _, event := range expired { h.broadcast(event) }
}

func (h *PresenceHub) disconnectSession(sessionID string) {
	h.mu.Lock()
	var client *presenceClient
	for _, members := range h.instances {
		if candidate := members[sessionID]; candidate != nil { client = candidate; break }
	}
	h.mu.Unlock()
	if client != nil { _ = client.conn.Close() }
}

// EnableDurableEventDispatch suppresses the request-handler fast path for events
// already persisted in world_instance_events. The per-node dispatcher becomes
// the sole publisher for those events, preventing duplicates and preserving the
// database sequence order. Ephemeral presence and avatar frames remain local.
func (h *PresenceHub) EnableDurableEventDispatch() {
	h.mu.Lock()
	h.durableDispatch = true
	h.mu.Unlock()
}

func isDurableRuntimeEvent(event PresenceEvent) bool {
	if event.Sequence <= 0 { return false }
	switch {
	case strings.HasPrefix(event.Type, "entity."), strings.HasPrefix(event.Type, "terrain.layer."):
		return true
	case event.Type == "room.audio.state", event.Type == "terrain.chunk.updated":
		return true
	default:
		return false
	}
}

func (h *PresenceHub) publish(event PresenceEvent) {
	h.mu.Lock()
	suppress := h.durableDispatch && isDurableRuntimeEvent(event)
	h.mu.Unlock()
	if !suppress { h.broadcast(event) }
}

// publishFromDispatcher bypasses the local fast-path suppression and is only
// called after reading the committed event from the durable event log.
func (h *PresenceHub) publishFromDispatcher(event PresenceEvent) { h.broadcast(event) }

// publishRemoteTransient applies an ephemeral event received from PostgreSQL
// or locally accepted by the publisher. It never writes to the durable event log.
func (h *PresenceHub) publishRemoteTransient(event PresenceEvent) {
	h.mu.Lock()
	accepted := true
	if event.Type == "presence.joined" || event.Type == "presence.left" || event.Type == "presence.heartbeat" {
		bySession := h.presenceEvents[event.WorldInstanceID]
		if bySession == nil {
			bySession = make(map[string]PresenceEvent)
			h.presenceEvents[event.WorldInstanceID] = bySession
		}
		current, exists := bySession[event.SessionID]
		if event.Type == "presence.heartbeat" {
			if !exists || current.Type == "presence.left" || !event.At.After(current.At) {
				accepted = false
			} else {
				current.At = event.At
				bySession[event.SessionID] = current
			}
		} else if exists && !event.At.After(current.At) {
			accepted = false
		} else {
			bySession[event.SessionID] = event
			if event.Type == "presence.left" {
				if states := h.avatarStates[event.WorldInstanceID]; states != nil {
					delete(states, event.SessionID)
					if len(states) == 0 { delete(h.avatarStates, event.WorldInstanceID) }
				}
			}
		}
	} else if event.Type == "avatar.state" {
		if presence, exists := h.presenceEvents[event.WorldInstanceID][event.SessionID]; exists && presence.Type == "presence.left" {
			accepted = false
		} else {
			states := h.avatarStates[event.WorldInstanceID]
			if states == nil {
				states = make(map[string]PresenceEvent)
				h.avatarStates[event.WorldInstanceID] = states
			}
			current, exists := states[event.SessionID]
			if !exists || event.Sequence > current.Sequence { states[event.SessionID] = event } else { accepted = false }
		}
	}
	h.mu.Unlock()
	if accepted && event.Type != "presence.heartbeat" { h.broadcast(event) }
}

// localSnapshotEvents returns a point-in-time copy of this process's connected
// members and latest avatar frames. It is used only to answer another node's
// targeted snapshot request; it never queries or mutates durable world state.
func (h *PresenceHub) localSnapshotEvents(instanceID string) []PresenceEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.localSnapshotEventsLocked(instanceID)
}

// localSnapshotEventsAllBatched copies only one bounded event batch at a
// time. It never holds the hub lock while the caller publishes to PostgreSQL.
// Session IDs are captured per instance so the event payload memory remains
// bounded even when a node has a large number of connected sessions.
func (h *PresenceHub) localSnapshotEventsAllBatched(batchSize int, publish func([]PresenceEvent) error) error {
	if batchSize <= 0 {
		return errors.New("presence snapshot batch size must be positive")
	}
	if publish == nil {
		return errors.New("presence snapshot publisher is required")
	}
	h.mu.Lock()
	instanceIDs := make([]string, 0, len(h.instances))
	for instanceID := range h.instances {
		instanceIDs = append(instanceIDs, instanceID)
	}
	h.mu.Unlock()
	sort.Strings(instanceIDs)

	for _, instanceID := range instanceIDs {
		h.mu.Lock()
		sessionIDs := make([]string, 0, len(h.instances[instanceID]))
		for sessionID := range h.instances[instanceID] {
			sessionIDs = append(sessionIDs, sessionID)
		}
		h.mu.Unlock()
		sort.Strings(sessionIDs)

		for start := 0; start < len(sessionIDs); start += batchSize {
			end := start + batchSize
			if end > len(sessionIDs) {
				end = len(sessionIDs)
			}
			h.mu.Lock()
			events := make([]PresenceEvent, 0, (end-start)*2)
			for _, sessionID := range sessionIDs[start:end] {
				member := h.instances[instanceID][sessionID]
				if member == nil {
					continue
				}
				lastSeen := member.lastSeenAt
				if lastSeen.IsZero() {
					lastSeen = member.joinedAt
				}
				events = append(events, PresenceEvent{
					ProtocolVersion: runtimeProtocolVersion, Type: "presence.joined",
					WorldInstanceID: instanceID, SessionID: member.principal.SessionID,
					UserID: member.principal.UserID, At: lastSeen,
				})
				if state, ok := h.avatarStates[instanceID][sessionID]; ok {
					events = append(events, state)
				}
			}
			h.mu.Unlock()
			if len(events) > 0 {
				if err := publish(events); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (h *PresenceHub) localSnapshotEventsLocked(instanceID string) []PresenceEvent {
	members := h.instances[instanceID]
	events := make([]PresenceEvent, 0, len(members)*2)
	for sessionID, member := range members {
		lastSeen := member.lastSeenAt
		if lastSeen.IsZero() { lastSeen = member.joinedAt }
		events = append(events, PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"presence.joined", WorldInstanceID:instanceID, SessionID:member.principal.SessionID, UserID:member.principal.UserID, At:lastSeen})
		if state, ok := h.avatarStates[instanceID][sessionID]; ok { events = append(events, state) }
	}
	return events
}

func (h *PresenceHub) publishAvatarState(event PresenceEvent) {
	h.mu.Lock()
	states := h.avatarStates[event.WorldInstanceID]
	if states == nil {
		states = make(map[string]PresenceEvent)
		h.avatarStates[event.WorldInstanceID] = states
	}
	states[event.SessionID] = event
	h.mu.Unlock()
	h.broadcast(event)
}

func (h *PresenceHub) broadcast(event PresenceEvent) {
	h.mu.Lock()
	members := make([]*presenceClient, 0, len(h.instances[event.WorldInstanceID]))
	for _, member := range h.instances[event.WorldInstanceID] { members = append(members, member) }
	h.mu.Unlock()
	for _, member := range members {
		if err := member.send(event); err != nil { _ = member.conn.Close() }
	}
}

type RuntimeHandler struct {
	Store RuntimeStore
	Audio RoomAudioStore
	Hub *PresenceHub
	Fanout RuntimeTransientFanout
	Upgrader websocket.Upgrader
}

func (h RuntimeHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/worlds/{worldID}/enter", auth.Middleware(http.HandlerFunc(h.enter)))
	mux.Handle("POST /api/v1/sessions/{sessionID}/leave", auth.Middleware(http.HandlerFunc(h.leave)))
	h.registerRecovery(mux, auth)
	h.registerRuntimeSnapshots(mux, auth)
	mux.HandleFunc("GET /api/v1/instances/{instanceID}/realtime", h.realtime)
}

func (h RuntimeHandler) leave(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionID")
	if !uuidPattern.MatchString(sessionID) { writeError(w, http.StatusBadRequest, "invalid_session_id", "sessionID must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	if err := h.Store.LeaveWorldSession(r.Context(), sessionID, principal.UserID); err != nil {
		if errors.Is(err, ErrRuntimeAccess) { writeError(w, http.StatusForbidden, "forbidden", "session does not belong to the authenticated user"); return }
		writeError(w, http.StatusInternalServerError, "leave_failed", "could not leave world session")
		return
	}
	if h.Hub != nil { h.Hub.disconnectSession(sessionID) }
	w.WriteHeader(http.StatusNoContent)
}

func (h RuntimeHandler) enter(w http.ResponseWriter, r *http.Request) {
	worldID := r.PathValue("worldID")
	if !uuidPattern.MatchString(worldID) { writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID"); return }
	var in EnterWorldInput
	if err := decodeJSON(w, r, &in); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
	if !uuidPattern.MatchString(in.ScenePackageID) { writeError(w, http.StatusBadRequest, "invalid_scene_package_id", "scene_package_id must be a UUID"); return }
	principal, ok := identity.FromContext(r.Context())
	if !ok { writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required"); return }
	result, err := h.Store.EnterWorld(r.Context(), principal.UserID, worldID, in)
	switch {
	case errors.Is(err, ErrRuntimeAccess), errors.Is(err, ErrNotFound):
		writeError(w, http.StatusForbidden, "world_access_denied", "world or scene package is unavailable")
	case errors.Is(err, ErrRuntimeProtocol):
		writeError(w, http.StatusBadRequest, "unsupported_protocol", err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "runtime_enter_failed", "could not enter world")
	default:
		writeJSON(w, http.StatusCreated, result)
	}
}

func (h RuntimeHandler) realtime(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instanceID")
	if !uuidPattern.MatchString(instanceID) { http.Error(w, "invalid instance id", http.StatusBadRequest); return }
	if h.Store == nil || h.Hub == nil { http.Error(w, "runtime unavailable", http.StatusServiceUnavailable); return }
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	token := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
	if token == authHeader || token == "" { http.Error(w, "missing bearer ticket", http.StatusUnauthorized); return }
	principal, err := h.Store.ConsumeWorldSessionTicket(r.Context(), token, instanceID)
	if err != nil || principal.WorldInstanceID != instanceID { http.Error(w, "invalid or expired ticket", http.StatusUnauthorized); return }
	upgrader := h.Upgrader
	if upgrader.ReadBufferSize == 0 { upgrader.ReadBufferSize = 1024 }
	if upgrader.WriteBufferSize == 0 { upgrader.WriteBufferSize = 1024 }
	if upgrader.CheckOrigin == nil {
		upgrader.CheckOrigin = func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			return origin == "" || strings.EqualFold(origin, "http://"+r.Host) || strings.EqualFold(origin, "https://"+r.Host)
		}
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil { return }
	client := &presenceClient{principal:principal, conn:conn, joinedAt:time.Now().UTC()}
	h.Hub.expireRemotePresence(client.joinedAt)
	h.Hub.join(client)
	joined := PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"presence.joined", WorldInstanceID:principal.WorldInstanceID, SessionID:principal.SessionID, UserID:principal.UserID, At:client.joinedAt}
	if h.Fanout != nil {
		_ = h.Fanout.Publish(r.Context(), joined)
		_ = h.Fanout.Publish(r.Context(), PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"presence.snapshot.request", WorldInstanceID:principal.WorldInstanceID, SessionID:principal.SessionID, UserID:principal.UserID, At:client.joinedAt})
	}
	defer func(){
		if h.Hub.leave(client) && h.Fanout != nil {
			left := PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"presence.left", WorldInstanceID:principal.WorldInstanceID, SessionID:principal.SessionID, UserID:principal.UserID, At:time.Now().UTC()}
			_ = h.Fanout.Publish(context.Background(), left)
		}
		_ = conn.Close()
	}()
	if h.Audio != nil {
		state, audioErr := h.Audio.GetRoomAudioState(r.Context(), principal.UserID, instanceID)
		if audioErr != nil { _ = conn.Close(); return }
		payload, _ := json.Marshal(state)
		_ = client.send(PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"room.audio.state", WorldInstanceID:instanceID, SessionID:principal.SessionID, UserID:principal.UserID, Revision:state.Revision, Payload:payload, At:state.UpdatedAt})
	}
	conn.SetReadLimit(4096)
	_ = conn.SetReadDeadline(time.Now().Add(90*time.Second))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(90*time.Second)) })
	var lastSequence uint64
	var lastPosition [3]float64
	hasLastPosition := false
	var lastAccepted time.Time
	for {
		messageType, message, err := conn.ReadMessage()
		if err != nil { return }
		if messageType != websocket.TextMessage { continue }
		var envelope struct {
			ProtocolVersion int    `json:"protocol_version"`
			Type            string `json:"type"`
		}
		if err := json.Unmarshal(message, &envelope); err != nil { continue }
		if envelope.ProtocolVersion != runtimeProtocolVersion { continue }
		if envelope.Type == "room.audio.set" {
			if h.Audio == nil { continue }
			var input RoomAudioInput
			if err := json.Unmarshal(message, &input); err != nil { continue }
			mutation, setErr := h.Audio.SetRoomAudioState(r.Context(), principal.UserID, instanceID, input)
			if setErr != nil { payload, _ := json.Marshal(map[string]string{"code":roomAudioErrorCode(setErr)}); _ = client.send(PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"command.rejected", WorldInstanceID:instanceID, SessionID:principal.SessionID, UserID:principal.UserID, Payload:payload, At:time.Now().UTC()}); continue }
			payload, _ := json.Marshal(mutation.State)
			h.Hub.publish(PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"room.audio.state", WorldInstanceID:instanceID, SessionID:principal.SessionID, UserID:principal.UserID, Sequence:mutation.Sequence, Revision:mutation.State.Revision, Payload:payload, At:mutation.State.UpdatedAt})
			continue
		}
		if envelope.Type == "session.ack" {
			var input struct { Sequence int64 `json:"sequence"` }
			if err := json.Unmarshal(message, &input); err != nil { continue }
			store, ok := h.Store.(RuntimeEventRecoveryStore)
			if !ok { continue }
			acknowledged, ackErr := store.AcknowledgeRuntimeEvents(r.Context(), principal.SessionID, principal.UserID, input.Sequence)
			if ackErr != nil {
				payload, _ := json.Marshal(map[string]string{"code":"ack_rejected"})
				_ = client.send(PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"command.rejected", WorldInstanceID:instanceID, SessionID:principal.SessionID, UserID:principal.UserID, Payload:payload, At:time.Now().UTC()})
				continue
			}
			payload, _ := json.Marshal(map[string]int64{"last_ack_server_sequence":acknowledged})
			_ = client.send(PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"session.ack.ack", WorldInstanceID:instanceID, SessionID:principal.SessionID, UserID:principal.UserID, Sequence:acknowledged, Payload:payload, At:time.Now().UTC()})
			continue
		}
		if envelope.Type == "session.heartbeat" {
			if err := h.Store.RenewWorldSession(r.Context(), principal); err != nil { return }
			now := time.Now().UTC()
			h.Hub.touchLocalSession(principal.SessionID, now)
			h.Hub.expireRemotePresence(now)
			if h.Fanout != nil {
				_ = h.Fanout.Publish(r.Context(), PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"presence.heartbeat", WorldInstanceID:principal.WorldInstanceID, SessionID:principal.SessionID, UserID:principal.UserID, At:now})
			}
			_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
			_ = client.send(PresenceEvent{ProtocolVersion: runtimeProtocolVersion, Type: "session.heartbeat.ack",
				WorldInstanceID: principal.WorldInstanceID, SessionID: principal.SessionID,
				UserID: principal.UserID, At: time.Now().UTC()})
			continue
		}
		var input AvatarStateInput
		if err := json.Unmarshal(message, &input); err != nil { continue }
		now := time.Now()
		event, valid := validateAvatarState(input, principal, lastSequence, lastPosition,
			hasLastPosition, lastAccepted, now)
		if !valid { continue }
		lastSequence = input.Sequence
		lastPosition = input.Position
		hasLastPosition = true
		lastAccepted = now
		if h.Fanout != nil {
			if err := h.Fanout.Publish(r.Context(), event); err != nil {
				h.Hub.publishAvatarState(event)
			}
		} else {
			h.Hub.publishAvatarState(event)
		}
	}
}
