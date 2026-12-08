package world

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type EntityTransform struct {
	Position [3]float64 `json:"position"`
	Rotation [4]float64 `json:"rotation"`
	Scale [3]float64 `json:"scale"`
}

type Entity struct {
	ID string `json:"id"`
	WorldID string `json:"world_id"`
	InstanceID string `json:"instance_id"`
	OwnerUserID string `json:"owner_user_id,omitempty"`
	EntityType string `json:"entity_type"`
	Transform EntityTransform `json:"transform"`
	Components json.RawMessage `json:"components"`
	Revision int64 `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type CreateEntityInput struct {
	EntityType string `json:"entity_type"`
	Transform EntityTransform `json:"transform"`
	Components json.RawMessage `json:"components,omitempty"`
}

type UpdateEntityInput struct {
	BaseRevision int64 `json:"base_revision"`
	Transform *EntityTransform `json:"transform,omitempty"`
	Components json.RawMessage `json:"components,omitempty"`
}

type EntityMutation struct {
	ActorUserID string
	Entity Entity
	Sequence int64
	EventType string
}

type EntityStore interface {
	CreateEntity(context.Context, string, string, CreateEntityInput) (EntityMutation, error)
	UpdateEntity(context.Context, string, string, string, UpdateEntityInput) (EntityMutation, error)
	DeleteEntity(context.Context, string, string, string, int64) (EntityMutation, error)
	ListEntities(context.Context, string, string) ([]Entity, error)
}

var (
	ErrEntityForbidden = errors.New("entity edit forbidden")
	ErrEntityNotFound = errors.New("entity not found")
	ErrEntityRevision = errors.New("entity revision conflict")
)

func validateTransform(t EntityTransform) error {
	for _, v := range t.Position {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 1000000 {
			return errors.New("position values must be finite and within +/-1000000")
		}
	}
	norm := 0.0
	for _, v := range t.Rotation {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 1 {
			return errors.New("rotation quaternion values must be finite and between -1 and 1")
		}
		norm += v*v
	}
	if norm < 0.000001 { return errors.New("rotation quaternion must not be zero") }
	for _, v := range t.Scale {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0.001 || v > 10000 {
			return errors.New("scale values must be finite and between 0.001 and 10000")
		}
	}
	return nil
}

func normalizeComponents(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 { return []byte("{}"), nil }
	if len(raw) > 64*1024 { return nil, errors.New("components exceed 64 KiB") }
	var value map[string]json.RawMessage
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return nil, errors.New("components must be a JSON object")
	}
	return json.Marshal(value)
}

 
// validateEntityComponents enforces the wire contract shared with the Viewer.
// GLTF assets must be package-relative references in the same world; arbitrary
// HTTPS URLs are deliberately rejected so Runtime data cannot direct the Viewer
// to an untrusted host. The Scene Origin still verifies the package grant and
// manifest membership before serving any bytes.
func validateEntityComponents(entityType, worldID string, raw []byte) error {
	var components map[string]json.RawMessage
	if err := json.Unmarshal(raw, &components); err != nil || components == nil {
		return errors.New("components must be a JSON object")
	}

	switch entityType {
	case "primitive":
		var shape string
		if value, ok := components["primitive_shape"]; ok {
			if err := json.Unmarshal(value, &shape); err != nil {
				return errors.New("primitive_shape must be a string")
			}
		} else if value, ok := components["shape"]; ok {
			if err := json.Unmarshal(value, &shape); err != nil {
				return errors.New("shape must be a string")
			}
		} else {
			shape = "box"
		}
		switch shape {
		case "box", "cube", "sphere", "cylinder", "cone", "torus":
			return nil
		default:
			return errors.New("unsupported primitive shape")
		}
	case "gltf_instance":
		var assetURI string
		value, ok := components["asset_uri"]
		if !ok || json.Unmarshal(value, &assetURI) != nil {
			return errors.New("gltf_instance requires an asset_uri string")
		}
		return validateScenePackageAssetURI(assetURI, worldID)
	default:
		return errors.New("unsupported entity_type")
	}
}

func validateScenePackageAssetURI(assetURI, worldID string) error {
	if len(assetURI) == 0 || len(assetURI) > 2048 || !uuidPattern.MatchString(worldID) {
		return errors.New("invalid scene package asset reference")
	}
	u, err := url.Parse(assetURI)
	if err != nil || u.Scheme != "inrealm" || u.Host != "worlds" ||
		u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" ||
		u.Opaque != "" || u.RawPath != "" || u.EscapedPath() != u.Path {
		return errors.New("asset_uri must be a canonical inrealm scene package reference")
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(parts) < 6 || parts[1] != "packages" || parts[4] != "assets" ||
		!uuidPattern.MatchString(parts[0]) || !strings.EqualFold(parts[0], worldID) ||
		!uuidPattern.MatchString(parts[2]) || !isSafeAssetPathSegment(parts[3]) {
		return errors.New("asset_uri must reference a package in the entity world")
	}
	for _, segment := range parts[5:] {
		if !isSafeAssetPathSegment(segment) {
			return errors.New("asset_uri contains an unsafe package-relative path")
		}
	}
	return nil
}

func isSafeAssetPathSegment(segment string) bool {
	if segment == "" || segment == "." || segment == ".." || len(segment) > 128 {
		return false
	}
	for _, ch := range segment {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' ||
			ch >= '0' && ch <= '9' || ch == '.' || ch == '_' || ch == '-' || ch == '+') {
			return false
		}
	}
	return true
}

func scanEntity(row interface{ Scan(...any) error }) (Entity, error) {
	var entity Entity
	var owner sql.NullString
	var transform, components []byte
	err := row.Scan(&entity.ID, &entity.WorldID, &entity.InstanceID, &owner,
		&entity.EntityType, &transform, &components, &entity.Revision, &entity.CreatedAt, &entity.UpdatedAt)
	if err != nil { return Entity{}, err }
	if owner.Valid { entity.OwnerUserID = owner.String }
	if err := json.Unmarshal(transform, &entity.Transform); err != nil {
		return Entity{}, fmt.Errorf("decode entity transform: %w", err)
	}
	if len(components) == 0 { components = []byte("{}") }
	entity.Components = append(json.RawMessage(nil), components...)
	return entity, nil
}

const entityReturning = `id::text, world_id::text, instance_id::text, owner_user_id::text,
	entity_type, transform, components, revision, created_at, updated_at`

func (s SQLStore) checkEntityEditor(ctx context.Context, tx *sql.Tx, userID, instanceID string) (string, error) {
	var worldID string
	err := tx.QueryRowContext(ctx, `
		SELECT i.world_id::text
		FROM world_instances i
		JOIN world_memberships m ON m.world_id = i.world_id
		JOIN world_sessions s ON s.instance_id = i.id AND s.user_id = m.user_id
		WHERE i.id = $1 AND m.user_id = $2
		  AND m.membership_role IN ('owner', 'admin', 'editor')
		  AND s.status = 'active' AND s.lease_expires_at > now()
		FOR UPDATE OF i`, instanceID, userID).Scan(&worldID)
	if errors.Is(err, sql.ErrNoRows) { return "", ErrEntityForbidden }
	if err != nil { return "", fmt.Errorf("check entity edit permission: %w", err) }
	return worldID, nil
}

func checkEntityNotLandLinkset(ctx context.Context,tx *sql.Tx,entityID string) error {
	var linked bool
	if err:=tx.QueryRowContext(ctx,`
		SELECT EXISTS(SELECT 1 FROM world_land_linksets
			WHERE entity_id=$1 AND state='active' AND deleted_at IS NULL)
	`,entityID).Scan(&linked);err!=nil{return fmt.Errorf("check land linkset ownership: %w",err)}
	if linked{return ErrEntityForbidden}
	return nil
}

func nextEntitySequence(ctx context.Context, tx *sql.Tx, instanceID string) (int64, error) {
	var sequence int64
	err := tx.QueryRowContext(ctx, `UPDATE world_instances SET last_event_sequence = last_event_sequence + 1,
		last_activity_at = now(), updated_at = now() WHERE id = $1 AND status = 'running'
		RETURNING last_event_sequence`, instanceID).Scan(&sequence)
	if errors.Is(err, sql.ErrNoRows) { return 0, ErrRuntimeAccess }
	if err != nil { return 0, fmt.Errorf("advance world event sequence: %w", err) }
	return sequence, nil
}

func insertEntityEvent(ctx context.Context, tx *sql.Tx, instanceID, actorID, entityID, eventType string, sequence int64, payload []byte) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO world_instance_events
		(instance_id, sequence, event_type, actor_user_id, entity_id, payload)
		VALUES($1, $2, $3, $4, $5, $6)`, instanceID, sequence, eventType, actorID, entityID, payload)
	if err != nil { return fmt.Errorf("append world entity event: %w", err) }
	return nil
}

func (s SQLStore) CreateEntity(ctx context.Context, userID, instanceID string, in CreateEntityInput) (EntityMutation, error) {
	in.EntityType = strings.TrimSpace(in.EntityType)
	if in.EntityType == "" || len(in.EntityType) > 64 { return EntityMutation{}, errors.New("entity_type must be 1 to 64 characters") }
	if err := validateTransform(in.Transform); err != nil { return EntityMutation{}, err }
	components, err := normalizeComponents(in.Components)
	if err != nil { return EntityMutation{}, err }
	transform, _ := json.Marshal(in.Transform)

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return EntityMutation{}, err }
	defer tx.Rollback()
	worldID, err := s.checkEntityEditor(ctx, tx, userID, instanceID)
	if err != nil { return EntityMutation{}, err }
	if err := validateEntityComponents(in.EntityType, worldID, components); err != nil { return EntityMutation{}, err }
	entity, err := scanEntity(tx.QueryRowContext(ctx, `INSERT INTO world_entities
		(world_id, instance_id, owner_user_id, entity_type, transform, components)
		VALUES($1, $2, $3, $4, $5, $6) RETURNING `+entityReturning,
		worldID, instanceID, userID, in.EntityType, transform, components))
	if err != nil { return EntityMutation{}, fmt.Errorf("create world entity: %w", err) }
	sequence, err := nextEntitySequence(ctx, tx, instanceID)
	if err != nil { return EntityMutation{}, err }
	payload, _ := json.Marshal(entity)
	if err := insertEntityEvent(ctx, tx, instanceID, userID, entity.ID, "entity.created", sequence, payload); err != nil { return EntityMutation{}, err }
	if err := tx.Commit(); err != nil { return EntityMutation{}, err }
	return EntityMutation{ActorUserID:userID, Entity:entity, Sequence:sequence, EventType:"entity.created"}, nil
}

func (s SQLStore) UpdateEntity(ctx context.Context, userID, instanceID, entityID string, in UpdateEntityInput) (EntityMutation, error) {
	if in.BaseRevision < 1 { return EntityMutation{}, errors.New("base_revision must be positive") }
	if in.Transform == nil && len(in.Components) == 0 { return EntityMutation{}, errors.New("transform or components must be supplied") }
	var transform any
	if in.Transform != nil {
		if err := validateTransform(*in.Transform); err != nil { return EntityMutation{}, err }
		encoded, _ := json.Marshal(*in.Transform)
		transform = encoded
	}
	var components []byte
	if len(in.Components) > 0 {
		encoded, err := normalizeComponents(in.Components)
		if err != nil { return EntityMutation{}, err }
		components = encoded
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return EntityMutation{}, err }
	defer tx.Rollback()
	worldID, err := s.checkEntityEditor(ctx, tx, userID, instanceID)
	if err != nil { return EntityMutation{}, err }
	if err:=checkEntityNotLandLinkset(ctx,tx,entityID);err!=nil{return EntityMutation{},err}
	if len(in.Components) > 0 {
		var entityType string
		err := tx.QueryRowContext(ctx, `SELECT entity_type FROM world_entities
			WHERE id = $1 AND instance_id = $2 AND deleted_at IS NULL FOR UPDATE`,
			entityID, instanceID).Scan(&entityType)
		if errors.Is(err, sql.ErrNoRows) { return EntityMutation{}, ErrEntityNotFound }
		if err != nil { return EntityMutation{}, err }
		if err := validateEntityComponents(entityType, worldID, components); err != nil {
			return EntityMutation{}, err
		}
	}
	entity, err := scanEntity(tx.QueryRowContext(ctx, `UPDATE world_entities SET
		transform = COALESCE($4, transform), components = COALESCE($5, components),
		revision = revision + 1, updated_at = now()
		WHERE id = $1 AND instance_id = $2 AND deleted_at IS NULL AND revision = $3
		RETURNING `+entityReturning, entityID, instanceID, in.BaseRevision, transform, components))
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if checkErr := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM world_entities WHERE id=$1 AND instance_id=$2 AND deleted_at IS NULL)", entityID, instanceID).Scan(&exists); checkErr != nil { return EntityMutation{}, checkErr }
		if exists { return EntityMutation{}, ErrEntityRevision }
		return EntityMutation{}, ErrEntityNotFound
	}
	if err != nil { return EntityMutation{}, fmt.Errorf("update world entity: %w", err) }
	sequence, err := nextEntitySequence(ctx, tx, instanceID)
	if err != nil { return EntityMutation{}, err }
	payload, _ := json.Marshal(entity)
	if err := insertEntityEvent(ctx, tx, instanceID, userID, entity.ID, "entity.updated", sequence, payload); err != nil { return EntityMutation{}, err }
	if err := tx.Commit(); err != nil { return EntityMutation{}, err }
	return EntityMutation{ActorUserID:userID, Entity:entity, Sequence:sequence, EventType:"entity.updated"}, nil
}

func (s SQLStore) DeleteEntity(ctx context.Context, userID, instanceID, entityID string, baseRevision int64) (EntityMutation, error) {
	if baseRevision < 1 { return EntityMutation{}, errors.New("base_revision must be positive") }
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return EntityMutation{}, err }
	defer tx.Rollback()
	if _, err := s.checkEntityEditor(ctx, tx, userID, instanceID); err != nil { return EntityMutation{}, err }
	if err:=checkEntityNotLandLinkset(ctx,tx,entityID);err!=nil{return EntityMutation{},err}
	entity, err := scanEntity(tx.QueryRowContext(ctx, `UPDATE world_entities SET deleted_at = now(),
		revision = revision + 1, updated_at = now()
		WHERE id = $1 AND instance_id = $2 AND deleted_at IS NULL AND revision = $3
		RETURNING `+entityReturning, entityID, instanceID, baseRevision))
	if errors.Is(err, sql.ErrNoRows) { return EntityMutation{}, ErrEntityRevision }
	if err != nil { return EntityMutation{}, fmt.Errorf("delete world entity: %w", err) }
	sequence, err := nextEntitySequence(ctx, tx, instanceID)
	if err != nil { return EntityMutation{}, err }
	payload, _ := json.Marshal(map[string]any{"id":entity.ID,"revision":entity.Revision})
	if err := insertEntityEvent(ctx, tx, instanceID, userID, entity.ID, "entity.deleted", sequence, payload); err != nil { return EntityMutation{}, err }
	if err := tx.Commit(); err != nil { return EntityMutation{}, err }
	return EntityMutation{ActorUserID:userID, Entity:entity, Sequence:sequence, EventType:"entity.deleted"}, nil
}

func (s SQLStore) ListEntities(ctx context.Context, userID, instanceID string) ([]Entity, error) {
	var sessionID string
	err := s.DB.QueryRowContext(ctx, `SELECT s.id::text
		FROM world_instances i JOIN world_sessions s ON s.instance_id=i.id
		WHERE i.id=$1 AND s.user_id=$2 AND s.status='active'
		  AND s.lease_expires_at>now() AND i.status='running'
		ORDER BY s.last_seen_at DESC LIMIT 1`, instanceID, userID).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) { return nil, ErrEntityForbidden }
	if err != nil { return nil, fmt.Errorf("find active entity session: %w", err) }
	// An active session is not a permanent entitlement. Recheck world membership,
	// visibility and the selected scene-package grant on every entity-list read.
	if err := s.checkRuntimeSessionAccess(ctx, sessionID, userID); err != nil {
		return nil, ErrEntityForbidden
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+entityReturning+`
		FROM world_entities WHERE instance_id=$1 AND deleted_at IS NULL ORDER BY created_at, id`, instanceID)
	if err != nil { return nil, err }
	defer rows.Close()
	entities := make([]Entity,0)
	for rows.Next() {
		entity, err := scanEntity(rows)
		if err != nil { return nil, err }
		entities=append(entities,entity)
	}
	return entities, rows.Err()
}


type EntityEventRecord struct {
	Sequence int64           `json:"sequence"`
	Type     string          `json:"type"`
	WorldInstanceID string   `json:"world_instance_id"`
	SessionID string          `json:"session_id"`
	UserID string             `json:"user_id"`
	EntityID string           `json:"entity_id"`
	Revision int64            `json:"revision"`
	Payload json.RawMessage   `json:"payload"`
}

type EntityEventStore interface {
	ListEntityEvents(context.Context, string, string, int64, int) ([]EntityEventRecord, bool, error)
}

func (s SQLStore) ListEntityEvents(ctx context.Context, userID, instanceID string, after int64, limit int) ([]EntityEventRecord, bool, error) {
	if after < 0 || limit < 1 || limit > 500 {
		return nil, false, errors.New("invalid event cursor or limit")
	}
	var allowed bool
	if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM world_instances i JOIN world_sessions s ON s.instance_id=i.id
		WHERE i.id=$1 AND s.user_id=$2 AND s.status='active' AND s.lease_expires_at>now())`,
		instanceID, userID).Scan(&allowed); err != nil {
		return nil, false, err
	}
	if !allowed { return nil, false, ErrEntityForbidden }

	rows, err := s.DB.QueryContext(ctx, `SELECT sequence, event_type, actor_user_id::text, entity_id::text, payload
		FROM world_instance_events
		WHERE instance_id=$1 AND sequence>$2 AND event_type LIKE 'entity.%'
		ORDER BY sequence ASC LIMIT $3`, instanceID, after, limit+1)
	if err != nil { return nil, false, fmt.Errorf("query entity event replay: %w", err) }
	defer rows.Close()

	events := make([]EntityEventRecord, 0, limit)
	for rows.Next() {
		var event EntityEventRecord
		var actor, entityID sql.NullString
		var payload []byte
		if err := rows.Scan(&event.Sequence, &event.Type, &actor, &entityID, &payload); err != nil {
			return nil, false, err
		}
		if !strings.HasPrefix(event.Type, "entity.") { continue }
		if actor.Valid { event.UserID = actor.String }
		if entityID.Valid { event.EntityID = entityID.String }
		event.WorldInstanceID = instanceID
		event.SessionID = ""
		event.Payload = append(json.RawMessage(nil), payload...)
		var revision struct { Revision int64 `json:"revision"` }
		if err := json.Unmarshal(payload, &revision); err != nil { return nil, false, fmt.Errorf("decode replay event revision: %w", err) }
		event.Revision = revision.Revision
		events = append(events, event)
	}
	if err := rows.Err(); err != nil { return nil, false, err }
	hasMore := len(events) > limit
	if hasMore { events = events[:limit] }
	return events, hasMore, nil
}

func parseEntityEventCursor(r *http.Request) (int64, int, error) {
	after := int64(0)
	limit := 100
	if raw := r.URL.Query().Get("after"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 { return 0, 0, errors.New("after must be a non-negative integer") }
		after = parsed
	}
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 500 { return 0, 0, errors.New("limit must be between 1 and 500") }
		limit = parsed
	}
	return after, limit, nil
}

type EntityHandler struct {
	Store EntityStore
	Hub *PresenceHub
}

func (h EntityHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("GET /api/v1/instances/{instanceID}/entities",auth.Middleware(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/instances/{instanceID}/entities",auth.Middleware(http.HandlerFunc(h.create)))
	mux.Handle("PATCH /api/v1/instances/{instanceID}/entities/{entityID}",auth.Middleware(http.HandlerFunc(h.update)))
	mux.Handle("DELETE /api/v1/instances/{instanceID}/entities/{entityID}",auth.Middleware(http.HandlerFunc(h.delete)))
	mux.Handle("GET /api/v1/instances/{instanceID}/entity-events",auth.Middleware(http.HandlerFunc(h.replay)))
}

func (h EntityHandler) replay(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instanceID")
	if !uuidPattern.MatchString(instanceID) {
		writeError(w, http.StatusBadRequest, "invalid_instance_id", "instanceID must be a UUID")
		return
	}
	after, limit, err := parseEntityEventCursor(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_event_cursor", err.Error())
		return
	}
	store, ok := h.Store.(EntityEventStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "event_replay_unavailable", "entity event replay is unavailable")
		return
	}
	principal, _ := identity.FromContext(r.Context())
	events, hasMore, err := store.ListEntityEvents(r.Context(), principal.UserID, instanceID, after, limit)
	if errors.Is(err, ErrEntityForbidden) {
		writeError(w, http.StatusForbidden, "forbidden", "active world session required")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "entity_event_replay_failed", "could not replay entity events")
		return
	}
	nextAfter := after
	if len(events) > 0 { nextAfter = events[len(events)-1].Sequence }
	writeJSON(w, http.StatusOK, map[string]any{
		"events": events, "next_after": nextAfter, "has_more": hasMore,
	})
}

func (h EntityHandler) list(w http.ResponseWriter,r *http.Request) {
	instanceID:=r.PathValue("instanceID")
	if !uuidPattern.MatchString(instanceID) { writeError(w,http.StatusBadRequest,"invalid_instance_id","instanceID must be a UUID");return }
	p,_:=identity.FromContext(r.Context())
	items,err:=h.Store.ListEntities(r.Context(),p.UserID,instanceID)
	if errors.Is(err,ErrEntityForbidden) { writeError(w,http.StatusForbidden,"forbidden","active world session required");return }
	if err!=nil { writeError(w,http.StatusInternalServerError,"entity_list_failed","could not list entities");return }
	writeJSON(w,http.StatusOK,map[string]any{"items":items})
}

func (h EntityHandler) create(w http.ResponseWriter,r *http.Request) {
	instanceID:=r.PathValue("instanceID")
	if !uuidPattern.MatchString(instanceID) { writeError(w,http.StatusBadRequest,"invalid_instance_id","instanceID must be a UUID");return }
	var in CreateEntityInput
	if err:=decodeJSON(w,r,&in);err!=nil { writeError(w,http.StatusBadRequest,"invalid_json",err.Error());return }
	p,_:=identity.FromContext(r.Context())
	mutation,err:=h.Store.CreateEntity(r.Context(),p.UserID,instanceID,in)
	h.respondMutation(w,mutation,err)
}

func (h EntityHandler) update(w http.ResponseWriter,r *http.Request) {
	instanceID,entityID:=r.PathValue("instanceID"),r.PathValue("entityID")
	if !uuidPattern.MatchString(instanceID)||!uuidPattern.MatchString(entityID) { writeError(w,http.StatusBadRequest,"invalid_id","instanceID and entityID must be UUIDs");return }
	var in UpdateEntityInput
	if err:=decodeJSON(w,r,&in);err!=nil { writeError(w,http.StatusBadRequest,"invalid_json",err.Error());return }
	p,_:=identity.FromContext(r.Context())
	mutation,err:=h.Store.UpdateEntity(r.Context(),p.UserID,instanceID,entityID,in)
	h.respondMutation(w,mutation,err)
}

func parseEntityDeleteBaseRevision(w http.ResponseWriter, r *http.Request) (int64, error) {
	if queryRevision := r.URL.Query().Get("base_revision"); queryRevision != "" {
		parsed, err := strconv.ParseInt(queryRevision, 10, 64)
		if err != nil || parsed < 1 {
			return 0, errors.New("base_revision must be a positive integer")
		}
		return parsed, nil
	}
	var input struct { BaseRevision int64 `json:"base_revision"` }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		return 0, err
	}
	if input.BaseRevision < 1 {
		return 0, errors.New("base_revision must be a positive integer")
	}
	return input.BaseRevision, nil
}

func (h EntityHandler) delete(w http.ResponseWriter,r *http.Request) {
	instanceID,entityID:=r.PathValue("instanceID"),r.PathValue("entityID")
	if !uuidPattern.MatchString(instanceID)||!uuidPattern.MatchString(entityID) { writeError(w,http.StatusBadRequest,"invalid_id","instanceID and entityID must be UUIDs");return }
	baseRevision, err := parseEntityDeleteBaseRevision(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_base_revision", err.Error())
		return
	}
	p,_:=identity.FromContext(r.Context())
	mutation,err:=h.Store.DeleteEntity(r.Context(),p.UserID,instanceID,entityID,baseRevision)
	h.respondMutation(w,mutation,err)
}

func (h EntityHandler) respondMutation(w http.ResponseWriter,m EntityMutation,err error) {
	switch {
	case errors.Is(err,ErrEntityForbidden),errors.Is(err,ErrRuntimeAccess):
		writeError(w,http.StatusForbidden,"forbidden","world edit permission required")
	case errors.Is(err,ErrEntityNotFound):
		writeError(w,http.StatusNotFound,"entity_not_found","entity not found")
	case errors.Is(err,ErrEntityRevision):
		writeError(w,http.StatusConflict,"revision_conflict","entity changed; reload before editing")
	case err!=nil:
		writeError(w,http.StatusBadRequest,"invalid_entity_operation",err.Error())
	default:
		eventPayload,_:=json.Marshal(m.Entity)
		if m.EventType=="entity.deleted" { eventPayload,_=json.Marshal(map[string]any{"id":m.Entity.ID,"revision":m.Entity.Revision}) }
		if h.Hub!=nil { h.Hub.publish(PresenceEvent{ProtocolVersion:runtimeProtocolVersion,Type:m.EventType,WorldInstanceID:m.Entity.InstanceID,SessionID:"",UserID:m.ActorUserID,Sequence:m.Sequence,EntityID:m.Entity.ID,Revision:m.Entity.Revision,Payload:eventPayload,At:time.Now().UTC()}) }
		writeJSON(w,http.StatusOK,map[string]any{"entity":m.Entity,"sequence":m.Sequence})
	}
}
