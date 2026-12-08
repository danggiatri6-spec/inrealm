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
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
	"github.com/gorilla/websocket"
)

const (
	runtimeProtocolVersion = 1
	runtimePingInterval = 25 * time.Second
	runtimePongWait = 70 * time.Second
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
	WSTicket string `json:"ws_ticket"`
	WSTicketExpiresAt time.Time `json:"ws_ticket_expires_at"`
	RealtimePath string `json:"realtime_path"`
}

type PresencePrincipal struct {
	WorldInstanceID string
	SessionID string
	UserID string
}

type RuntimeStore interface {
	EnterWorld(context.Context, string, string, EnterWorldInput) (EnterWorldResult, error)
	ConsumeWorldSessionTicket(context.Context, string, string) (PresencePrincipal, error)
	RenewWorldSession(context.Context, PresencePrincipal) error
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
			status = CASE WHEN world_instances.status = 'sleeping' THEN 'running' ELSE world_instances.status END
		RETURNING id::text, runtime_epoch`, worldID, in.ScenePackageID, in.RoomKey).Scan(&instanceID, &epoch)
	if err != nil { return EnterWorldResult{}, fmt.Errorf("resolve world instance: %w", err) }

	var sessionID string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO world_sessions(world_id, instance_id, user_id, status, lease_expires_at, protocol_version, client_build)
		VALUES($1, $2, $3, 'active', now() + interval '90 seconds', $4, $5)
		ON CONFLICT(instance_id, user_id) WHERE status IN ('active', 'suspended')
		DO UPDATE SET status = 'active', last_seen_at = now(),
			lease_expires_at = now() + interval '90 seconds',
			protocol_version = EXCLUDED.protocol_version, client_build = EXCLUDED.client_build
		RETURNING id::text`, worldID, instanceID, userID, in.ProtocolVersion, in.ClientBuild).Scan(&sessionID)
	if err != nil { return EnterWorldResult{}, fmt.Errorf("create world session: %w", err) }

	expiresAt := time.Now().UTC().Add(30 * time.Second)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO world_session_tickets(token_hash, session_id, user_id, world_id, instance_id, protocol_version, expires_at)
		VALUES($1, $2, $3, $4, $5, $6, $7)`, hash[:], sessionID, userID, worldID, instanceID, in.ProtocolVersion, expiresAt); err != nil {
		return EnterWorldResult{}, fmt.Errorf("create websocket ticket: %w", err)
	}
	if err := tx.Commit(); err != nil { return EnterWorldResult{}, fmt.Errorf("commit world enter: %w", err) }
	return EnterWorldResult{
		WorldInstanceID: instanceID, SessionID: sessionID, RuntimeEpoch: epoch,
		WSTicket: ticket, WSTicketExpiresAt: expiresAt,
		RealtimePath: "/api/v1/instances/" + instanceID + "/realtime",
	}, nil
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
		FROM world_sessions s
		WHERE t.token_hash = $1 AND t.instance_id = $2 AND t.consumed_at IS NULL AND t.revoked_at IS NULL
		  AND t.expires_at > now() AND s.id = t.session_id AND s.status = 'active'
		  AND s.lease_expires_at > now()
		RETURNING t.instance_id::text, t.session_id::text, t.user_id::text`, hash[:], expectedInstanceID).Scan(
		&p.WorldInstanceID, &p.SessionID, &p.UserID)
	if errors.Is(err, sql.ErrNoRows) { return PresencePrincipal{}, ErrRuntimeTicket }
	if err != nil { return PresencePrincipal{}, fmt.Errorf("consume websocket ticket: %w", err) }
	if _, err := tx.ExecContext(ctx, `UPDATE world_sessions SET last_seen_at = now(),
		lease_expires_at = now() + interval '90 seconds' WHERE id = $1`, p.SessionID); err != nil {
		return PresencePrincipal{}, fmt.Errorf("renew world session: %w", err)
	}
	if err := tx.Commit(); err != nil { return PresencePrincipal{}, err }
	return p, nil
}

// RenewWorldSession extends only a currently active, unexpired session.
// An expired session must re-enter the world and obtain a new ticket.
func (s SQLStore) RenewWorldSession(ctx context.Context, principal PresencePrincipal) error {
	result, err := s.DB.ExecContext(ctx, `
		UPDATE world_sessions
		SET last_seen_at = now(), lease_expires_at = now() + interval '90 seconds'
		WHERE id = $1 AND instance_id = $2 AND user_id = $3
		  AND status = 'active' AND lease_expires_at > now()`,
		principal.SessionID, principal.WorldInstanceID, principal.UserID)
	if err != nil { return fmt.Errorf("renew world session: %w", err) }
	rows, err := result.RowsAffected()
	if err != nil { return fmt.Errorf("check world session renewal: %w", err) }
	if rows != 1 { return ErrRuntimeSessionExpired }
	return nil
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
}

type presenceClient struct {
	principal PresencePrincipal
	conn *websocket.Conn
	writeMu sync.Mutex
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
}

func NewPresenceHub() *PresenceHub {
	return &PresenceHub{instances: make(map[string]map[string]*presenceClient)}
}

func (h *PresenceHub) join(c *presenceClient) {
	h.mu.Lock()
	members := h.instances[c.principal.WorldInstanceID]
	if members == nil { members = make(map[string]*presenceClient); h.instances[c.principal.WorldInstanceID] = members }
	existing := make([]PresencePrincipal, 0, len(members))
	for _, member := range members { existing = append(existing, member.principal) }
	previous := members[c.principal.SessionID]
	members[c.principal.SessionID] = c
	h.mu.Unlock()
	if previous != nil && previous != c { _ = previous.conn.Close() }
	for _, member := range existing {
		_ = c.send(PresenceEvent{ProtocolVersion: runtimeProtocolVersion, Type:"presence.joined", WorldInstanceID:c.principal.WorldInstanceID, SessionID:member.SessionID, UserID:member.UserID, At:time.Now().UTC()})
	}
	h.broadcast(PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"presence.joined", WorldInstanceID:c.principal.WorldInstanceID, SessionID:c.principal.SessionID, UserID:c.principal.UserID, At:time.Now().UTC()})
}

func (h *PresenceHub) leave(c *presenceClient) {
	h.mu.Lock()
	members := h.instances[c.principal.WorldInstanceID]
	removed := false
	if members != nil && members[c.principal.SessionID] == c {
		delete(members, c.principal.SessionID)
		removed = true
		if len(members) == 0 { delete(h.instances, c.principal.WorldInstanceID) }
	}
	h.mu.Unlock()
	if removed {
		h.broadcast(PresenceEvent{ProtocolVersion:runtimeProtocolVersion, Type:"presence.left", WorldInstanceID:c.principal.WorldInstanceID, SessionID:c.principal.SessionID, UserID:c.principal.UserID, At:time.Now().UTC()})
	}
}

func (h *PresenceHub) publish(event PresenceEvent) { h.broadcast(event) }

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
	Hub *PresenceHub
	Upgrader websocket.Upgrader
}

func (h RuntimeHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/worlds/{worldID}/enter", auth.Middleware(http.HandlerFunc(h.enter)))
	mux.HandleFunc("GET /api/v1/instances/{instanceID}/realtime", h.realtime)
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
	client := &presenceClient{principal:principal, conn:conn}
	h.Hub.join(client)
	defer func(){ h.Hub.leave(client); _ = conn.Close() }()
	conn.SetReadLimit(1024)
	_ = conn.SetReadDeadline(time.Now().Add(runtimePongWait))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(runtimePongWait)) })
	keepAliveCtx, stopKeepAlive := context.WithCancel(r.Context())
	defer stopKeepAlive()
	keepAliveDone := make(chan struct{})
	go func() {
		defer close(keepAliveDone)
		ticker := time.NewTicker(runtimePingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-keepAliveCtx.Done(): return
			case <-ticker.C:
				renewCtx, cancel := context.WithTimeout(keepAliveCtx, 5*time.Second)
				err := h.Store.RenewWorldSession(renewCtx, principal)
				cancel()
				if err != nil { _ = conn.Close(); return }
				if err := conn.WriteControl(websocket.PingMessage, []byte("inrealm-keepalive"), time.Now().Add(5*time.Second)); err != nil { _ = conn.Close(); return }
			}
		}
	}()
	for {
		if _, _, err := conn.ReadMessage(); err != nil { break }
	}
	stopKeepAlive()
	_ = conn.Close()
	<-keepAliveDone
}
