package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrSkyboxNotFound  = errors.New("skybox binding not found")
	ErrSkyboxForbidden = errors.New("caller cannot manage or access skybox binding")
	ErrSkyboxConflict  = errors.New("skybox is already registered on this grid")
	ErrSkyboxAmbiguous = errors.New("more than one active skybox contains this position")
	ErrInvalidSkybox   = errors.New("invalid skybox binding")
	gridIDPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
)

type SkyboxBinding struct {
	ID             string    `json:"id"`
	SkyboxID       string    `json:"skybox_id"`
	WorldID        string    `json:"world_id"`
	CreatedByUserID string   `json:"created_by_user_id"`
	ScenePackageID string    `json:"scene_package_id"`
	RoomKey        string    `json:"room_key"`
	GridID         string    `json:"grid_id"`
	RegionID       string    `json:"region_id"`
	RegionHandle   int64     `json:"region_handle"`
	MinX           float64   `json:"min_x"`
	MinY           float64   `json:"min_y"`
	MinZ           float64   `json:"min_z"`
	MaxX           float64   `json:"max_x"`
	MaxY           float64   `json:"max_y"`
	MaxZ           float64   `json:"max_z"`
	Revision       int64     `json:"revision"`
	Active         bool      `json:"active"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type PutSkyboxBindingInput struct {
	SkyboxID       string  `json:"skybox_id"`
	ScenePackageID string  `json:"scene_package_id"`
	RoomKey        string  `json:"room_key"`
	GridID         string  `json:"grid_id"`
	RegionID       string  `json:"region_id"`
	RegionHandle   int64   `json:"region_handle"`
	MinX           float64 `json:"min_x"`
	MinY           float64 `json:"min_y"`
	MinZ           float64 `json:"min_z"`
	MaxX           float64 `json:"max_x"`
	MaxY           float64 `json:"max_y"`
	MaxZ           float64 `json:"max_z"`
}

type SkyboxPosition struct {
	GridID       string
	RegionID     string
	RegionHandle int64
	X            float64
	Y            float64
	Z            float64
}

type SkyboxStore interface {
	PutSkyboxBinding(ctx context.Context, actorID, worldID string, in PutSkyboxBindingInput) (SkyboxBinding, error)
	DeleteSkyboxBinding(ctx context.Context, actorID, worldID, skyboxID string) error
	ListMySkyboxBindings(ctx context.Context, userID string) ([]SkyboxBinding, error)
	ResolveSkyboxBinding(ctx context.Context, userID string, position SkyboxPosition) (SkyboxBinding, error)
}

type SQLSkyboxStore struct { DB *sql.DB }

const skyboxColumns = `id::text, skybox_id::text, world_id::text, created_by_user_id::text, scene_package_id::text,
	room_key, grid_id, region_id::text, region_handle, min_x, min_y, min_z,
	max_x, max_y, max_z, revision, active, created_at, updated_at`

func scanSkybox(row interface{ Scan(...any) error }) (SkyboxBinding, error) {
	var item SkyboxBinding
	err := row.Scan(&item.ID, &item.SkyboxID, &item.WorldID, &item.CreatedByUserID, &item.ScenePackageID,
		&item.RoomKey, &item.GridID, &item.RegionID, &item.RegionHandle,
		&item.MinX, &item.MinY, &item.MinZ, &item.MaxX, &item.MaxY, &item.MaxZ,
		&item.Revision, &item.Active, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func validateSkyboxInput(in PutSkyboxBindingInput) error {
	in.GridID = strings.TrimSpace(in.GridID)
	in.RoomKey = strings.TrimSpace(in.RoomKey)
	if !uuidPattern.MatchString(in.SkyboxID) || !uuidPattern.MatchString(in.ScenePackageID) ||
		!uuidPattern.MatchString(in.RegionID) || !gridIDPattern.MatchString(in.GridID) ||
		in.RegionHandle < 0 || in.RoomKey == "" || len(in.RoomKey) > 128 {
		return ErrInvalidSkybox
	}
	values := []float64{in.MinX, in.MinY, in.MinZ, in.MaxX, in.MaxY, in.MaxZ}
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) { return ErrInvalidSkybox }
	}
	if in.MinX < 0 || in.MinY < 0 || in.MaxX > 256 || in.MaxY > 256 ||
		in.MinX >= in.MaxX || in.MinY >= in.MaxY || in.MinZ >= in.MaxZ {
		return ErrInvalidSkybox
	}
	return nil
}

func (s SQLSkyboxStore) PutSkyboxBinding(ctx context.Context, actorID, worldID string, in PutSkyboxBindingInput) (SkyboxBinding, error) {
	if s.DB == nil { return SkyboxBinding{}, errors.New("skybox database is not configured") }
	if !uuidPattern.MatchString(worldID) { return SkyboxBinding{}, ErrInvalidSkybox }
	if err := validateSkyboxInput(in); err != nil { return SkyboxBinding{}, err }
	item, err := scanSkybox(s.DB.QueryRowContext(ctx, `
		INSERT INTO world_skybox_bindings
			(skybox_id, world_id, scene_package_id, room_key, grid_id, region_id, region_handle,
			 min_x, min_y, min_z, max_x, max_y, max_z, created_by_user_id)
		SELECT $1, w.id, p.id, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14
		FROM worlds w
		JOIN world_scene_packages p ON p.id = $3 AND p.world_id = w.id AND p.status = 'published'
		WHERE w.id = $2 AND w.lifecycle_state = 'active'
		  AND (w.owner_user_id = $14 OR EXISTS (
			SELECT 1 FROM world_memberships m
			WHERE m.world_id = w.id AND m.user_id = $14
			  AND m.membership_role IN ('owner', 'admin')
		  ) OR EXISTS (
			SELECT 1
			FROM world_scene_entitlements e
			LEFT JOIN world_subscriptions sub ON sub.id = e.subscription_id
			WHERE e.user_id = $14 AND e.scene_package_id = p.id
			  AND e.revoked_at IS NULL AND e.starts_at <= now()
			  AND (e.expires_at IS NULL OR e.expires_at > now())
			  AND (e.source_type <> 'subscription' OR (
				sub.id IS NOT NULL AND sub.status IN ('active', 'trialing')
				AND sub.current_period_start <= now() AND sub.current_period_end > now()
				AND EXISTS (
					SELECT 1 FROM world_plan_scene_packages mapping
					WHERE mapping.world_id = sub.world_id AND mapping.plan_code = sub.plan_code
					  AND mapping.scene_package_id = p.id
				)
			  ))
		  ))
		RETURNING `+skyboxColumns,
		in.SkyboxID, worldID, in.ScenePackageID, in.RoomKey, in.GridID, in.RegionID,
		in.RegionHandle, in.MinX, in.MinY, in.MinZ, in.MaxX, in.MaxY, in.MaxZ, actorID))
	if err == nil { return item, nil }
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" { return SkyboxBinding{}, ErrSkyboxConflict }
	if !errors.Is(err, sql.ErrNoRows) { return SkyboxBinding{}, fmt.Errorf("register skybox binding: %w", err) }

	var exists, manager, packageOK bool
	if checkErr := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM worlds WHERE id=$1)", worldID).Scan(&exists); checkErr != nil {
		return SkyboxBinding{}, fmt.Errorf("check skybox world: %w", checkErr)
	}
	if !exists { return SkyboxBinding{}, ErrNotFound }
	if checkErr := s.DB.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM worlds w WHERE w.id=$1 AND
			(w.owner_user_id=$2 OR EXISTS(SELECT 1 FROM world_memberships m
			 WHERE m.world_id=w.id AND m.user_id=$2 AND m.membership_role IN ('owner','admin'))))
	`, worldID, actorID).Scan(&manager); checkErr != nil {
		return SkyboxBinding{}, fmt.Errorf("check skybox management permission: %w", checkErr)
	}
	if !manager {
		access, accessErr := (SQLStore{DB:s.DB}).GetScenePackageAccess(ctx, actorID, worldID, in.ScenePackageID)
		if accessErr != nil || !access.Allowed { return SkyboxBinding{}, ErrSkyboxForbidden }
	}
	if checkErr := s.DB.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM world_scene_packages
		 WHERE id=$1 AND world_id=$2 AND status='published')
	`, in.ScenePackageID, worldID).Scan(&packageOK); checkErr != nil {
		return SkyboxBinding{}, fmt.Errorf("check skybox scene package: %w", checkErr)
	}
	if !packageOK { return SkyboxBinding{}, ErrNotFound }
	return SkyboxBinding{}, ErrNotFound
}

func (s SQLSkyboxStore) DeleteSkyboxBinding(ctx context.Context, actorID, worldID, skyboxID string) error {
	if !uuidPattern.MatchString(worldID) || !uuidPattern.MatchString(skyboxID) { return ErrInvalidSkybox }
	result, err := s.DB.ExecContext(ctx, `
		DELETE FROM world_skybox_bindings b
		USING worlds w
		WHERE b.world_id=w.id AND b.world_id=$1 AND b.skybox_id=$2
		  AND (b.created_by_user_id=$3 OR w.owner_user_id=$3 OR EXISTS (
			SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$3
			  AND m.membership_role IN ('owner','admin')
		  ))
	`, worldID, skyboxID, actorID)
	if err != nil { return fmt.Errorf("delete skybox binding: %w", err) }
	affected, err := result.RowsAffected()
	if err != nil { return fmt.Errorf("read skybox delete result: %w", err) }
	if affected > 0 { return nil }
	var exists, manager bool
	if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM worlds WHERE id=$1)", worldID).Scan(&exists); err != nil { return err }
	if !exists { return ErrNotFound }
	if err := s.DB.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM worlds w WHERE w.id=$1 AND
			(w.owner_user_id=$2 OR EXISTS(SELECT 1 FROM world_memberships m
			 WHERE m.world_id=w.id AND m.user_id=$2 AND m.membership_role IN ('owner','admin'))))
	`, worldID, actorID).Scan(&manager); err != nil { return err }
	if !manager { return ErrSkyboxForbidden }
	return ErrSkyboxNotFound
}

func (s SQLSkyboxStore) ListMySkyboxBindings(ctx context.Context, userID string) ([]SkyboxBinding, error) {
	if s.DB == nil { return nil, errors.New("skybox database is not configured") }
	rows, err := s.DB.QueryContext(ctx, "SELECT "+skyboxColumns+" FROM world_skybox_bindings WHERE created_by_user_id = $1 ORDER BY created_at DESC, id", userID)
	if err != nil { return nil, fmt.Errorf("list user scene deployments: %w", err) }
	defer rows.Close()
	items := make([]SkyboxBinding, 0)
	for rows.Next() {
		item, scanErr := scanSkybox(rows)
		if scanErr != nil { return nil, fmt.Errorf("scan user scene deployment: %w", scanErr) }
		items = append(items, item)
	}
	if err := rows.Err(); err != nil { return nil, fmt.Errorf("iterate user scene deployments: %w", err) }
	return items, nil
}
func (s SQLSkyboxStore) ResolveSkyboxBinding(ctx context.Context, userID string, position SkyboxPosition) (SkyboxBinding, error) {
	if s.DB == nil { return SkyboxBinding{}, errors.New("skybox database is not configured") }
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+skyboxColumns+`
		FROM world_skybox_bindings
		WHERE active = TRUE AND grid_id = $1 AND region_id = $2 AND region_handle = $3
		  AND $4 >= min_x AND $4 < max_x
		  AND $5 >= min_y AND $5 < max_y
		  AND $6 >= min_z AND $6 < max_z
		ORDER BY id
	`, position.GridID, position.RegionID, position.RegionHandle, position.X, position.Y, position.Z)
	if err != nil { return SkyboxBinding{}, fmt.Errorf("query skybox position: %w", err) }
	defer rows.Close()
	matches := make([]SkyboxBinding, 0, 2)
	for rows.Next() {
		item, scanErr := scanSkybox(rows)
		if scanErr != nil { return SkyboxBinding{}, fmt.Errorf("scan skybox binding: %w", scanErr) }
		matches = append(matches, item)
		if len(matches) > 1 { return SkyboxBinding{}, ErrSkyboxAmbiguous }
	}
	if err := rows.Err(); err != nil { return SkyboxBinding{}, fmt.Errorf("iterate skybox bindings: %w", err) }
	if len(matches) == 0 { return SkyboxBinding{}, ErrSkyboxNotFound }

	item := matches[0]
	// A purchased package is a license to this immutable package, not to the
	// creator's private world. Authorize the package directly; do not require
	// membership in the publisher's world.
	access, err := (SQLStore{DB:s.DB}).GetScenePackageAccess(ctx, userID, item.WorldID, item.ScenePackageID)
	if err != nil {
		if errors.Is(err, ErrNotFound) { return SkyboxBinding{}, ErrSkyboxNotFound }
		return SkyboxBinding{}, fmt.Errorf("authorize skybox scene package: %w", err)
	}
	if !access.Allowed { return SkyboxBinding{}, ErrSkyboxNotFound }
	return item, nil
}

type SkyboxHandler struct { Store SkyboxStore }

func (h SkyboxHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/worlds/{worldID}/skyboxes", auth.Middleware(http.HandlerFunc(h.put)))
	mux.Handle("DELETE /api/v1/worlds/{worldID}/skyboxes/{skyboxID}", auth.Middleware(http.HandlerFunc(h.remove)))
	mux.Handle("GET /api/v1/skyboxes/resolve", auth.Middleware(http.HandlerFunc(h.resolve)))
	mux.Handle("GET /api/v1/me/scene-deployments", auth.Middleware(http.HandlerFunc(h.listMine)))
}

func (h SkyboxHandler) put(w http.ResponseWriter, r *http.Request) {
	worldID := r.PathValue("worldID")
	if !uuidPattern.MatchString(worldID) { writeError(w, http.StatusBadRequest, "invalid_world_id", "worldID must be a UUID"); return }
	var in PutSkyboxBindingInput
	if err := decodeJSON(w, r, &in); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
	in.GridID, in.RoomKey = strings.TrimSpace(in.GridID), strings.TrimSpace(in.RoomKey)
	if err := validateSkyboxInput(in); err != nil { writeError(w, http.StatusBadRequest, "invalid_skybox", err.Error()); return }
	principal, _ := identity.FromContext(r.Context())
	item, err := h.Store.PutSkyboxBinding(r.Context(), principal.UserID, worldID, in)
	switch {
	case errors.Is(err, ErrNotFound): writeError(w, http.StatusNotFound, "world_or_published_scene_not_found", "world or published scene package not found")
	case errors.Is(err, ErrSkyboxForbidden): writeError(w, http.StatusForbidden, "forbidden", "only world owner or admin can register a skybox")
	case errors.Is(err, ErrSkyboxConflict): writeError(w, http.StatusConflict, "skybox_conflict", "this SL skybox is already registered on this grid")
	case errors.Is(err, ErrInvalidSkybox): writeError(w, http.StatusBadRequest, "invalid_skybox", "skybox identity, room key or 3D bounds are invalid")
	case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not register skybox")
	default: writeJSON(w, http.StatusCreated, item)
	}
}

func (h SkyboxHandler) remove(w http.ResponseWriter, r *http.Request) {
	worldID, skyboxID := r.PathValue("worldID"), r.PathValue("skyboxID")
	if !uuidPattern.MatchString(worldID) || !uuidPattern.MatchString(skyboxID) {
		writeError(w, http.StatusBadRequest, "invalid_skybox_id", "worldID and skyboxID must be UUIDs"); return
	}
	principal, _ := identity.FromContext(r.Context())
	err := h.Store.DeleteSkyboxBinding(r.Context(), principal.UserID, worldID, skyboxID)
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrSkyboxNotFound): writeError(w, http.StatusNotFound, "not_found", "skybox binding not found")
	case errors.Is(err, ErrSkyboxForbidden): writeError(w, http.StatusForbidden, "forbidden", "only world owner or admin can remove a skybox")
	case errors.Is(err, ErrInvalidSkybox): writeError(w, http.StatusBadRequest, "invalid_skybox_id", "worldID and skyboxID must be UUIDs")
	case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not remove skybox")
	default: w.WriteHeader(http.StatusNoContent)
	}
}

func (h SkyboxHandler) listMine(w http.ResponseWriter, r *http.Request) {
	principal, _ := identity.FromContext(r.Context())
	items, err := h.Store.ListMySkyboxBindings(r.Context(), principal.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "could not list scene deployments")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
func (h SkyboxHandler) resolve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	gridID, regionID := strings.TrimSpace(q.Get("grid_id")), strings.TrimSpace(q.Get("region_id"))
	regionHandle, errHandle := strconv.ParseInt(q.Get("region_handle"), 10, 64)
	x, errX := strconv.ParseFloat(q.Get("x"), 64)
	y, errY := strconv.ParseFloat(q.Get("y"), 64)
	z, errZ := strconv.ParseFloat(q.Get("z"), 64)
	if !gridIDPattern.MatchString(gridID) || !uuidPattern.MatchString(regionID) ||
		errHandle != nil || regionHandle < 0 || errX != nil || errY != nil || errZ != nil ||
		math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) ||
		math.IsNaN(z) || math.IsInf(z, 0) {
		writeError(w, http.StatusBadRequest, "invalid_skybox_position", "grid, region identity, region handle and finite x/y/z coordinates are required"); return
	}
	principal, _ := identity.FromContext(r.Context())
	item, err := h.Store.ResolveSkyboxBinding(r.Context(), principal.UserID, SkyboxPosition{
		GridID:gridID, RegionID:regionID, RegionHandle:regionHandle, X:x, Y:y, Z:z,
	})
	switch {
	case errors.Is(err, ErrSkyboxNotFound): writeError(w, http.StatusNotFound, "skybox_not_found", "no accessible registered skybox contains this position")
	case errors.Is(err, ErrSkyboxAmbiguous): writeError(w, http.StatusConflict, "ambiguous_skybox", "multiple registered skyboxes contain this position")
	case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not resolve skybox")
	default: writeJSON(w, http.StatusOK, item)
	}
}
