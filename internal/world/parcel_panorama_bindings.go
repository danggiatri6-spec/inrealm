package world

import (
    "context"
    "database/sql"
    "errors"
    "fmt"
    "net/http"
    "strconv"
    "regexp"
    "strings"
    "time"

    "github.com/danggiatri6-spec/inrealm/internal/identity"
    "github.com/jackc/pgx/v5/pgconn"
)

var ErrParcelPanoramaNotFound = errors.New("parcel panorama binding not found")
var ErrParcelPanoramaConflict = errors.New("parcel already has a panorama binding")
var ErrInvalidParcelPanorama = errors.New("invalid parcel panorama binding")

type ParcelPanoramaBinding struct {
    ID string `json:"id"`
    WorldID string `json:"world_id"`
    ScenePackageID string `json:"scene_package_id"`
    RoomKey string `json:"room_key"`
    GridID string `json:"grid_id"`
    RegionID string `json:"region_id"`
    RegionHandle int64 `json:"region_handle"`
    ParcelID string `json:"parcel_id"`
    Revision int64 `json:"revision"`
    Active bool `json:"active"`
    CreatedAt time.Time `json:"created_at"`
    UpdatedAt time.Time `json:"updated_at"`
}

type PutParcelPanoramaBindingInput struct {
    ScenePackageID string `json:"scene_package_id"`
    RoomKey string `json:"room_key"`
    GridID string `json:"grid_id"`
    RegionID string `json:"region_id"`
    RegionHandle int64 `json:"region_handle"`
}

type ParcelPanoramaIdentity struct {
    GridID string
    RegionID string
    RegionHandle int64
    ParcelID string
}

type ParcelPanoramaStore interface {
    PutParcelPanoramaBinding(context.Context, string, string, string, PutParcelPanoramaBindingInput) (ParcelPanoramaBinding, error)
    DeleteParcelPanoramaBinding(context.Context, string, string, string) error
    ResolveParcelPanoramaBinding(context.Context, string, ParcelPanoramaIdentity) (ParcelPanoramaBinding, error)
}

type SQLParcelPanoramaStore struct { DB *sql.DB }

const parcelPanoramaColumns = `id::text, world_id::text, scene_package_id::text, room_key,
    grid_id, region_id::text, region_handle, parcel_id::text, revision, active, created_at, updated_at`

func scanParcelPanorama(row interface{ Scan(...any) error }) (ParcelPanoramaBinding, error) {
    var b ParcelPanoramaBinding
    err := row.Scan(&b.ID, &b.WorldID, &b.ScenePackageID, &b.RoomKey, &b.GridID,
        &b.RegionID, &b.RegionHandle, &b.ParcelID, &b.Revision, &b.Active, &b.CreatedAt, &b.UpdatedAt)
    return b, err
}

var parcelGridIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

func validateParcelPanoramaInput(parcelID string, in PutParcelPanoramaBindingInput) error {
    if !uuidPattern.MatchString(parcelID) || !uuidPattern.MatchString(in.ScenePackageID) ||
        !uuidPattern.MatchString(in.RegionID) || !parcelGridIDPattern.MatchString(strings.TrimSpace(in.GridID)) ||
        in.RegionHandle < 0 || strings.TrimSpace(in.RoomKey) == "" || len(strings.TrimSpace(in.RoomKey)) > 128 {
        return ErrInvalidParcelPanorama
    }
    return nil
}

func (s SQLParcelPanoramaStore) PutParcelPanoramaBinding(ctx context.Context, actorID, worldID, parcelID string, in PutParcelPanoramaBindingInput) (ParcelPanoramaBinding, error) {
    if s.DB == nil { return ParcelPanoramaBinding{}, errors.New("parcel panorama database is not configured") }
    if !uuidPattern.MatchString(worldID) { return ParcelPanoramaBinding{}, ErrInvalidParcelPanorama }
    in.GridID, in.RoomKey = strings.TrimSpace(in.GridID), strings.TrimSpace(in.RoomKey)
    if err := validateParcelPanoramaInput(parcelID, in); err != nil { return ParcelPanoramaBinding{}, err }
    b, err := scanParcelPanorama(s.DB.QueryRowContext(ctx, `
        INSERT INTO world_parcel_panorama_bindings
            (world_id, scene_package_id, room_key, grid_id, region_id, region_handle, parcel_id)
        SELECT w.id, p.id, $3, $4, $5, $6, $7
        FROM worlds w
        JOIN world_scene_packages p ON p.id=$2 AND p.world_id=w.id AND p.status='published'
        WHERE w.id=$1 AND w.lifecycle_state='active'
          AND (w.owner_user_id=$8 OR EXISTS (
            SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$8
              AND m.membership_role IN ('owner','admin')
          ))
        RETURNING `+parcelPanoramaColumns,
        worldID, in.ScenePackageID, in.RoomKey, in.GridID, in.RegionID, in.RegionHandle, parcelID, actorID))
    if err == nil { return b, nil }
    var pgErr *pgconn.PgError
    if errors.As(err, &pgErr) && pgErr.Code == "23505" { return ParcelPanoramaBinding{}, ErrParcelPanoramaConflict }
    if !errors.Is(err, sql.ErrNoRows) { return ParcelPanoramaBinding{}, fmt.Errorf("create parcel panorama binding: %w", err) }
    var exists, manager bool
    if checkErr := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM worlds WHERE id=$1)", worldID).Scan(&exists); checkErr != nil { return ParcelPanoramaBinding{}, checkErr }
    if !exists { return ParcelPanoramaBinding{}, ErrNotFound }
    if checkErr := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM worlds w WHERE w.id=$1 AND
        (w.owner_user_id=$2 OR EXISTS(SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$2 AND m.membership_role IN ('owner','admin'))))`, worldID, actorID).Scan(&manager); checkErr != nil { return ParcelPanoramaBinding{}, checkErr }
    if !manager { return ParcelPanoramaBinding{}, ErrSkyboxForbidden }
    return ParcelPanoramaBinding{}, ErrNotFound
}

func (s SQLParcelPanoramaStore) DeleteParcelPanoramaBinding(ctx context.Context, actorID, worldID, bindingID string) error {
    if !uuidPattern.MatchString(worldID) || !uuidPattern.MatchString(bindingID) { return ErrInvalidParcelPanorama }
    result, err := s.DB.ExecContext(ctx, `DELETE FROM world_parcel_panorama_bindings b USING worlds w
        WHERE b.world_id=w.id AND b.world_id=$1 AND b.id=$2
        AND (w.owner_user_id=$3 OR EXISTS (SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$3 AND m.membership_role IN ('owner','admin')))`, worldID, bindingID, actorID)
    if err != nil { return fmt.Errorf("delete parcel panorama binding: %w", err) }
    n, err := result.RowsAffected()
    if err != nil { return err }
    if n > 0 { return nil }
    var exists, manager bool
    if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM worlds WHERE id=$1)", worldID).Scan(&exists); err != nil { return err }
    if !exists { return ErrNotFound }
    if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM worlds w WHERE w.id=$1 AND
        (w.owner_user_id=$2 OR EXISTS(SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$2 AND m.membership_role IN ('owner','admin'))))`, worldID, actorID).Scan(&manager); err != nil { return err }
    if !manager { return ErrSkyboxForbidden }
    return ErrParcelPanoramaNotFound
}

func (s SQLParcelPanoramaStore) ResolveParcelPanoramaBinding(ctx context.Context, userID string, identity ParcelPanoramaIdentity) (ParcelPanoramaBinding, error) {
    if s.DB == nil { return ParcelPanoramaBinding{}, errors.New("parcel panorama database is not configured") }
    if !uuidPattern.MatchString(identity.ParcelID) || !uuidPattern.MatchString(identity.RegionID) ||
        !parcelGridIDPattern.MatchString(identity.GridID) || identity.RegionHandle < 0 {
        return ParcelPanoramaBinding{}, ErrInvalidParcelPanorama
    }
    b, err := scanParcelPanorama(s.DB.QueryRowContext(ctx, `SELECT `+parcelPanoramaColumns+`
        FROM world_parcel_panorama_bindings WHERE active=TRUE AND grid_id=$1 AND region_id=$2
          AND region_handle=$3 AND parcel_id=$4`,
        identity.GridID, identity.RegionID, identity.RegionHandle, identity.ParcelID))
    if errors.Is(err, sql.ErrNoRows) { return ParcelPanoramaBinding{}, ErrParcelPanoramaNotFound }
    if err != nil { return ParcelPanoramaBinding{}, fmt.Errorf("resolve parcel panorama binding: %w", err) }
    if _, err := (SQLStore{DB:s.DB}).Get(ctx, userID, b.WorldID); err != nil {
        if errors.Is(err, ErrNotFound) { return ParcelPanoramaBinding{}, ErrParcelPanoramaNotFound }
        return ParcelPanoramaBinding{}, fmt.Errorf("authorize parcel panorama world: %w", err)
    }
    access, err := (SQLStore{DB:s.DB}).GetScenePackageAccess(ctx, userID, b.WorldID, b.ScenePackageID)
    if err != nil {
        if errors.Is(err, ErrNotFound) { return ParcelPanoramaBinding{}, ErrParcelPanoramaNotFound }
        return ParcelPanoramaBinding{}, fmt.Errorf("authorize parcel panorama package: %w", err)
    }
    if !access.Allowed { return ParcelPanoramaBinding{}, ErrParcelPanoramaNotFound }
    return b, nil
}

type ParcelPanoramaHandler struct { Store ParcelPanoramaStore }

func (h ParcelPanoramaHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
    mux.Handle("PUT /api/v1/worlds/{worldID}/parcels/{parcelID}/panorama-binding", auth.Middleware(http.HandlerFunc(h.put)))
    mux.Handle("DELETE /api/v1/worlds/{worldID}/parcels/panorama-bindings/{bindingID}", auth.Middleware(http.HandlerFunc(h.remove)))
    mux.Handle("GET /api/v1/parcels/panorama/resolve", auth.Middleware(http.HandlerFunc(h.resolve)))
}

func (h ParcelPanoramaHandler) put(w http.ResponseWriter, r *http.Request) {
    worldID, parcelID := r.PathValue("worldID"), r.PathValue("parcelID")
    if !uuidPattern.MatchString(worldID) || !uuidPattern.MatchString(parcelID) { writeError(w, http.StatusBadRequest, "invalid_parcel_identity", "worldID and parcelID must be UUIDs"); return }
    var in PutParcelPanoramaBindingInput
    if err := decodeJSON(w, r, &in); err != nil { writeError(w, http.StatusBadRequest, "invalid_json", err.Error()); return }
    in.GridID, in.RoomKey = strings.TrimSpace(in.GridID), strings.TrimSpace(in.RoomKey)
    if err := validateParcelPanoramaInput(parcelID, in); err != nil { writeError(w, http.StatusBadRequest, "invalid_parcel_binding", "parcel, region, grid, package and room identity are required"); return }
    principal, _ := identity.FromContext(r.Context())
    b, err := h.Store.PutParcelPanoramaBinding(r.Context(), principal.UserID, worldID, parcelID, in)
    switch {
    case errors.Is(err, ErrNotFound): writeError(w, http.StatusNotFound, "world_or_published_scene_not_found", "world or published scene package not found")
    case errors.Is(err, ErrSkyboxForbidden): writeError(w, http.StatusForbidden, "forbidden", "only world owner or admin can bind a parcel")
    case errors.Is(err, ErrParcelPanoramaConflict): writeError(w, http.StatusConflict, "parcel_binding_conflict", "this parcel identity already has a panorama binding")
    case errors.Is(err, ErrInvalidParcelPanorama): writeError(w, http.StatusBadRequest, "invalid_parcel_binding", "parcel panorama identity is invalid")
    case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not create parcel panorama binding")
    default: writeJSON(w, http.StatusCreated, b)
    }
}

func (h ParcelPanoramaHandler) remove(w http.ResponseWriter, r *http.Request) {
    worldID, bindingID := r.PathValue("worldID"), r.PathValue("bindingID")
    if !uuidPattern.MatchString(worldID) || !uuidPattern.MatchString(bindingID) { writeError(w, http.StatusBadRequest, "invalid_binding_id", "worldID and bindingID must be UUIDs"); return }
    principal, _ := identity.FromContext(r.Context())
    err := h.Store.DeleteParcelPanoramaBinding(r.Context(), principal.UserID, worldID, bindingID)
    switch {
    case errors.Is(err, ErrNotFound), errors.Is(err, ErrParcelPanoramaNotFound): writeError(w, http.StatusNotFound, "not_found", "parcel panorama binding not found")
    case errors.Is(err, ErrSkyboxForbidden): writeError(w, http.StatusForbidden, "forbidden", "only world owner or admin can remove a parcel binding")
    case errors.Is(err, ErrInvalidParcelPanorama): writeError(w, http.StatusBadRequest, "invalid_binding_id", "worldID and bindingID must be UUIDs")
    case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not remove parcel panorama binding")
    default: w.WriteHeader(http.StatusNoContent)
    }
}

func (h ParcelPanoramaHandler) resolve(w http.ResponseWriter, r *http.Request) {
    q := r.URL.Query()
    gridID, regionID, parcelID := strings.TrimSpace(q.Get("grid_id")), strings.TrimSpace(q.Get("region_id")), strings.TrimSpace(q.Get("parcel_id"))
    regionHandle, err := strconv.ParseInt(q.Get("region_handle"), 10, 64)
    if !parcelGridIDPattern.MatchString(gridID) || !uuidPattern.MatchString(regionID) || !uuidPattern.MatchString(parcelID) || err != nil || regionHandle < 0 {
        writeError(w, http.StatusBadRequest, "invalid_parcel_identity", "grid_id, region_id, region_handle and parcel_id are required"); return
    }
    principal, _ := identity.FromContext(r.Context())
    b, err := h.Store.ResolveParcelPanoramaBinding(r.Context(), principal.UserID, ParcelPanoramaIdentity{GridID:gridID, RegionID:regionID, RegionHandle:regionHandle, ParcelID:parcelID})
    switch {
    case errors.Is(err, ErrParcelPanoramaNotFound): writeError(w, http.StatusNotFound, "parcel_panorama_not_found", "no accessible panorama is bound to this parcel")
    case errors.Is(err, ErrInvalidParcelPanorama): writeError(w, http.StatusBadRequest, "invalid_parcel_identity", "parcel identity is invalid")
    case err != nil: writeError(w, http.StatusInternalServerError, "internal_error", "could not resolve parcel panorama")
    default: writeJSON(w, http.StatusOK, b)
    }
}
