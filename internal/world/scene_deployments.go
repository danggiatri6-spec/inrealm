package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrSceneDeploymentNotFound = errors.New("scene deployment not found")
	ErrSceneDeploymentForbidden = errors.New("scene deployment access denied")
	ErrSceneDeploymentConflict = errors.New("scene deployment already exists at this SL location")
	ErrSceneDeploymentAmbiguous = errors.New("multiple scene deployments contain this SL position")
	ErrSceneDeploymentStale = errors.New("scene deployment revision is stale")
	ErrInvalidSceneDeployment = errors.New("invalid scene deployment")
)

var sceneDeploymentGridPattern = regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,31}$")

type SceneDeployment struct {
	ID string `json:"id"`
	OwnerUserID string `json:"owner_user_id"`
	TargetWorldID string `json:"target_world_id"`
	SourceWorldID string `json:"source_world_id"`
	SourcePackageID string `json:"source_package_id"`
	Name string `json:"name"`
	SkyboxID string `json:"skybox_id"`
	RoomKey string `json:"room_key"`
	GridID string `json:"grid_id"`
	RegionID string `json:"region_id"`
	RegionHandle int64 `json:"region_handle"`
	MinX float64 `json:"min_x"`
	MinY float64 `json:"min_y"`
	MinZ float64 `json:"min_z"`
	MaxX float64 `json:"max_x"`
	MaxY float64 `json:"max_y"`
	MaxZ float64 `json:"max_z"`
	Status string `json:"status"`
	Revision int64 `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type CreateSceneDeploymentInput struct {
	TargetWorldID string `json:"target_world_id"`
	SourcePackageID string `json:"source_package_id"`
	Name string `json:"name"`
	SkyboxID string `json:"skybox_id"`
	GridID string `json:"grid_id"`
	RegionID string `json:"region_id"`
	RegionHandle int64 `json:"region_handle"`
	MinX float64 `json:"min_x"`
	MinY float64 `json:"min_y"`
	MinZ float64 `json:"min_z"`
	MaxX float64 `json:"max_x"`
	MaxY float64 `json:"max_y"`
	MaxZ float64 `json:"max_z"`
}

type UpdateSceneDeploymentInput struct {
	ExpectedRevision int64 `json:"expected_revision"`
	Name *string `json:"name,omitempty"`
	SkyboxID *string `json:"skybox_id,omitempty"`
	GridID *string `json:"grid_id,omitempty"`
	RegionID *string `json:"region_id,omitempty"`
	RegionHandle *int64 `json:"region_handle,omitempty"`
	MinX *float64 `json:"min_x,omitempty"`
	MinY *float64 `json:"min_y,omitempty"`
	MinZ *float64 `json:"min_z,omitempty"`
	MaxX *float64 `json:"max_x,omitempty"`
	MaxY *float64 `json:"max_y,omitempty"`
	MaxZ *float64 `json:"max_z,omitempty"`
	Status *string `json:"status,omitempty"`
}

type SceneDeploymentPosition struct {
	GridID string
	RegionID string
	RegionHandle int64
	X float64
	Y float64
	Z float64
}

type SceneDeploymentStore interface {
	CreateSceneDeployment(context.Context, string, CreateSceneDeploymentInput) (SceneDeployment, error)
	ListMySceneDeployments(context.Context, string) ([]SceneDeployment, error)
	UpdateSceneDeployment(context.Context, string, string, UpdateSceneDeploymentInput) (SceneDeployment, error)
	DeleteSceneDeployment(context.Context, string, string) error
	ResolveSceneDeployment(context.Context, string, SceneDeploymentPosition) (SceneDeployment, error)
}

type SQLSceneDeploymentStore struct { DB *sql.DB }

const sceneDeploymentColumns = "id::text, owner_user_id::text, target_world_id::text, source_world_id::text, source_package_id::text, name, skybox_id::text, room_key, grid_id, region_id::text, region_handle, min_x, min_y, min_z, max_x, max_y, max_z, status, revision, created_at, updated_at"
const sceneDeploymentColumnsD = "d.id::text, d.owner_user_id::text, d.target_world_id::text, d.source_world_id::text, d.source_package_id::text, d.name, d.skybox_id::text, d.room_key, d.grid_id, d.region_id::text, d.region_handle, d.min_x, d.min_y, d.min_z, d.max_x, d.max_y, d.max_z, d.status, d.revision, d.created_at, d.updated_at"

func scanSceneDeployment(row interface{ Scan(...any) error }) (SceneDeployment, error) {
	var item SceneDeployment
	err := row.Scan(&item.ID, &item.OwnerUserID, &item.TargetWorldID, &item.SourceWorldID,
		&item.SourcePackageID, &item.Name, &item.SkyboxID, &item.RoomKey, &item.GridID,
		&item.RegionID, &item.RegionHandle, &item.MinX, &item.MinY, &item.MinZ,
		&item.MaxX, &item.MaxY, &item.MaxZ, &item.Status, &item.Revision,
		&item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func validateSceneDeploymentInput(in CreateSceneDeploymentInput) error {
	in.Name = strings.TrimSpace(in.Name)
	in.GridID = strings.TrimSpace(in.GridID)
	if !uuidPattern.MatchString(in.TargetWorldID) || !uuidPattern.MatchString(in.SourcePackageID) ||
		!uuidPattern.MatchString(in.SkyboxID) || !uuidPattern.MatchString(in.RegionID) ||
		!sceneDeploymentGridPattern.MatchString(in.GridID) || in.RegionHandle < 0 ||
		in.Name == "" || len(in.Name) > 120 {
		return ErrInvalidSceneDeployment
	}
	for _, value := range []float64{in.MinX, in.MinY, in.MinZ, in.MaxX, in.MaxY, in.MaxZ} {
		if math.IsNaN(value) || math.IsInf(value, 0) { return ErrInvalidSceneDeployment }
	}
	if in.MinX < 0 || in.MinY < 0 || in.MaxX > 256 || in.MaxY > 256 ||
		in.MinX >= in.MaxX || in.MinY >= in.MaxY || in.MinZ >= in.MaxZ {
		return ErrInvalidSceneDeployment
	}
	return nil
}

func (s SQLSceneDeploymentStore) CreateSceneDeployment(ctx context.Context, ownerID string, in CreateSceneDeploymentInput) (SceneDeployment, error) {
	if s.DB == nil { return SceneDeployment{}, errors.New("scene deployment database is not configured") }
	in.Name, in.GridID = strings.TrimSpace(in.Name), strings.TrimSpace(in.GridID)
	if err := validateSceneDeploymentInput(in); err != nil { return SceneDeployment{}, err }
	query := "WITH deployment_id AS (SELECT gen_random_uuid() AS id) " +
		"INSERT INTO scene_deployments (id, owner_user_id, target_world_id, source_world_id, source_package_id, name, skybox_id, room_key, grid_id, region_id, region_handle, min_x, min_y, min_z, max_x, max_y, max_z) " +
		"SELECT d.id, $1, target.id, source.id, p.id, $4, $5, 'd-' || replace(d.id::text, '-', ''), $6, $7, $8, $9, $10, $11, $12, $13, $14 " +
		"FROM deployment_id d JOIN worlds target ON target.id=$2 AND target.lifecycle_state='active' " +
		"JOIN world_memberships tm ON tm.world_id=target.id AND tm.user_id=$1 AND tm.membership_role IN ('owner','admin') " +
		"JOIN world_scene_packages p ON p.id=$3 AND p.status='published' " +
		"JOIN worlds source ON source.id=p.world_id AND source.lifecycle_state='active' " +
		"WHERE ((p.access_policy='world_access' AND (source.owner_user_id=$1 OR source.visibility='public' OR EXISTS(SELECT 1 FROM world_memberships sm WHERE sm.world_id=source.id AND sm.user_id=$1))) OR EXISTS (" +
		"SELECT 1 FROM world_scene_entitlements e LEFT JOIN world_subscriptions sub ON sub.id=e.subscription_id " +
		"WHERE e.user_id=$1 AND e.scene_package_id=p.id AND e.revoked_at IS NULL AND e.starts_at<=now() " +
		"AND (e.expires_at IS NULL OR e.expires_at>now()) AND (e.source_type<>'subscription' OR (" +
		"sub.id IS NOT NULL AND sub.status IN ('active','trialing') AND sub.current_period_start<=now() AND sub.current_period_end>now() " +
		"AND EXISTS (SELECT 1 FROM world_plan_scene_packages mapping WHERE mapping.world_id=sub.world_id AND mapping.plan_code=sub.plan_code AND mapping.scene_package_id=p.id))))) " +
		"RETURNING " + sceneDeploymentColumns
	item, err := scanSceneDeployment(s.DB.QueryRowContext(ctx, query, ownerID, in.TargetWorldID,
		in.SourcePackageID, in.Name, in.SkyboxID, in.GridID, in.RegionID, in.RegionHandle,
		in.MinX, in.MinY, in.MinZ, in.MaxX, in.MaxY, in.MaxZ))
	if err == nil { return item, nil }
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" { return SceneDeployment{}, ErrSceneDeploymentConflict }
	if !errors.Is(err, sql.ErrNoRows) { return SceneDeployment{}, fmt.Errorf("create scene deployment: %w", err) }
	var targetExists bool
	if checkErr := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM worlds WHERE id=$1)", in.TargetWorldID).Scan(&targetExists); checkErr != nil {
		return SceneDeployment{}, fmt.Errorf("check target world: %w", checkErr)
	}
	if !targetExists { return SceneDeployment{}, ErrNotFound }
	var canManageTarget bool
	if checkErr := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM worlds w WHERE w.id=$1 AND w.lifecycle_state='active' AND (w.owner_user_id=$2 OR EXISTS(SELECT 1 FROM world_memberships m WHERE m.world_id=w.id AND m.user_id=$2 AND m.membership_role IN ('owner','admin'))))", in.TargetWorldID, ownerID).Scan(&canManageTarget); checkErr != nil {
		return SceneDeployment{}, fmt.Errorf("check target world management permission: %w", checkErr)
	}
	if !canManageTarget { return SceneDeployment{}, ErrSceneDeploymentForbidden }
	var sourceWorldID string
	if checkErr := s.DB.QueryRowContext(ctx, "SELECT world_id::text FROM world_scene_packages WHERE id=$1 AND status='published'", in.SourcePackageID).Scan(&sourceWorldID); checkErr != nil {
		if errors.Is(checkErr, sql.ErrNoRows) { return SceneDeployment{}, ErrNotFound }
		return SceneDeployment{}, fmt.Errorf("check source package: %w", checkErr)
	}
	access, accessErr := (SQLStore{DB:s.DB}).GetScenePackageAccess(ctx, ownerID, sourceWorldID, in.SourcePackageID)
	if accessErr != nil || !access.Allowed { return SceneDeployment{}, ErrSceneDeploymentForbidden }
	return SceneDeployment{}, ErrNotFound
}

func (s SQLSceneDeploymentStore) ListMySceneDeployments(ctx context.Context, userID string) ([]SceneDeployment, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT "+sceneDeploymentColumns+" FROM scene_deployments WHERE owner_user_id=$1 ORDER BY created_at DESC, id", userID)
	if err != nil { return nil, fmt.Errorf("list scene deployments: %w", err) }
	defer rows.Close()
	items := make([]SceneDeployment, 0)
	for rows.Next() {
		item, scanErr := scanSceneDeployment(rows)
		if scanErr != nil { return nil, fmt.Errorf("scan scene deployment: %w", scanErr) }
		items = append(items, item)
	}
	if err := rows.Err(); err != nil { return nil, fmt.Errorf("iterate scene deployments: %w", err) }
	return items, nil
}

func (s SQLSceneDeploymentStore) UpdateSceneDeployment(ctx context.Context, ownerID, deploymentID string, in UpdateSceneDeploymentInput) (SceneDeployment, error) {
	if !uuidPattern.MatchString(deploymentID) || in.ExpectedRevision < 1 {
		return SceneDeployment{}, ErrInvalidSceneDeployment
	}
	if in.Name == nil && in.SkyboxID == nil && in.GridID == nil && in.RegionID == nil &&
		in.RegionHandle == nil && in.MinX == nil && in.MinY == nil && in.MinZ == nil &&
		in.MaxX == nil && in.MaxY == nil && in.MaxZ == nil && in.Status == nil {
		return SceneDeployment{}, ErrInvalidSceneDeployment
	}
	if in.Name != nil {
		value := strings.TrimSpace(*in.Name)
		if value == "" || len(value) > 120 { return SceneDeployment{}, ErrInvalidSceneDeployment }
		in.Name = &value
	}
	if in.SkyboxID != nil && !uuidPattern.MatchString(*in.SkyboxID) { return SceneDeployment{}, ErrInvalidSceneDeployment }
	if in.GridID != nil {
		value := strings.TrimSpace(*in.GridID)
		if !sceneDeploymentGridPattern.MatchString(value) { return SceneDeployment{}, ErrInvalidSceneDeployment }
		in.GridID = &value
	}
	if in.RegionID != nil && !uuidPattern.MatchString(*in.RegionID) { return SceneDeployment{}, ErrInvalidSceneDeployment }
	if in.RegionHandle != nil && *in.RegionHandle < 0 { return SceneDeployment{}, ErrInvalidSceneDeployment }
	if in.Status != nil && *in.Status != "active" && *in.Status != "suspended" { return SceneDeployment{}, ErrInvalidSceneDeployment }
	for _, value := range []*float64{in.MinX,in.MinY,in.MinZ,in.MaxX,in.MaxY,in.MaxZ} {
		if value != nil && (math.IsNaN(*value) || math.IsInf(*value,0)) { return SceneDeployment{}, ErrInvalidSceneDeployment }
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return SceneDeployment{}, fmt.Errorf("begin scene deployment update: %w", err) }
	defer tx.Rollback()
	current, err := scanSceneDeployment(tx.QueryRowContext(ctx,
		"SELECT "+sceneDeploymentColumns+" FROM scene_deployments WHERE id=$1 AND owner_user_id=$2 FOR UPDATE",
		deploymentID, ownerID))
	if errors.Is(err, sql.ErrNoRows) { return SceneDeployment{}, ErrSceneDeploymentNotFound }
	if err != nil { return SceneDeployment{}, fmt.Errorf("load scene deployment for update: %w", err) }
	if current.Revision != in.ExpectedRevision { return SceneDeployment{}, ErrSceneDeploymentStale }
	if in.Name != nil { current.Name = *in.Name }
	if in.SkyboxID != nil { current.SkyboxID = *in.SkyboxID }
	if in.GridID != nil { current.GridID = *in.GridID }
	if in.RegionID != nil { current.RegionID = *in.RegionID }
	if in.RegionHandle != nil { current.RegionHandle = *in.RegionHandle }
	if in.MinX != nil { current.MinX = *in.MinX }
	if in.MinY != nil { current.MinY = *in.MinY }
	if in.MinZ != nil { current.MinZ = *in.MinZ }
	if in.MaxX != nil { current.MaxX = *in.MaxX }
	if in.MaxY != nil { current.MaxY = *in.MaxY }
	if in.MaxZ != nil { current.MaxZ = *in.MaxZ }
	if in.Status != nil { current.Status = *in.Status }
	if current.MinX < 0 || current.MinY < 0 || current.MaxX > 256 || current.MaxY > 256 ||
		current.MinX >= current.MaxX || current.MinY >= current.MaxY || current.MinZ >= current.MaxZ {
		return SceneDeployment{}, ErrInvalidSceneDeployment
	}
	query := "UPDATE scene_deployments SET name=$3, skybox_id=$4, grid_id=$5, region_id=$6, region_handle=$7, " +
		"min_x=$8, min_y=$9, min_z=$10, max_x=$11, max_y=$12, max_z=$13, status=$14, " +
		"revision=revision+1, updated_at=now() WHERE id=$1 AND owner_user_id=$2 AND revision=$15 RETURNING " + sceneDeploymentColumns
	updated, err := scanSceneDeployment(tx.QueryRowContext(ctx, query, deploymentID, ownerID, current.Name,
		current.SkyboxID, current.GridID, current.RegionID, current.RegionHandle, current.MinX,
		current.MinY, current.MinZ, current.MaxX, current.MaxY, current.MaxZ, current.Status, in.ExpectedRevision))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" { return SceneDeployment{}, ErrSceneDeploymentConflict }
		return SceneDeployment{}, fmt.Errorf("update scene deployment: %w", err)
	}
	if err := tx.Commit(); err != nil { return SceneDeployment{}, fmt.Errorf("commit scene deployment update: %w", err) }
	return updated, nil
}

func (s SQLSceneDeploymentStore) DeleteSceneDeployment(ctx context.Context, ownerID, deploymentID string) error {
	if !uuidPattern.MatchString(deploymentID) { return ErrInvalidSceneDeployment }
	result, err := s.DB.ExecContext(ctx, "DELETE FROM scene_deployments WHERE id=$1 AND owner_user_id=$2", deploymentID, ownerID)
	if err != nil { return fmt.Errorf("delete scene deployment: %w", err) }
	affected, err := result.RowsAffected()
	if err != nil { return fmt.Errorf("read scene deployment delete result: %w", err) }
	if affected == 0 { return ErrSceneDeploymentNotFound }
	return nil
}

func (s SQLSceneDeploymentStore) ResolveSceneDeployment(ctx context.Context, userID string, position SceneDeploymentPosition) (SceneDeployment, error) {
	if !sceneDeploymentGridPattern.MatchString(position.GridID) || !uuidPattern.MatchString(position.RegionID) ||
		position.RegionHandle < 0 || math.IsNaN(position.X) || math.IsInf(position.X,0) ||
		math.IsNaN(position.Y) || math.IsInf(position.Y,0) || math.IsNaN(position.Z) || math.IsInf(position.Z,0) {
		return SceneDeployment{}, ErrInvalidSceneDeployment
	}
	query := "SELECT " + sceneDeploymentColumnsD + " FROM scene_deployments d " +
		"JOIN worlds target ON target.id=d.target_world_id AND target.lifecycle_state='active' " +
		"JOIN world_scene_packages p ON p.id=d.source_package_id AND p.world_id=d.source_world_id AND p.status='published' " +
		"JOIN worlds source ON source.id=d.source_world_id AND source.lifecycle_state='active' " +
		"WHERE d.status='active' AND d.grid_id=$1 AND d.region_id=$2 AND d.region_handle=$3 " +
		"AND $4>=d.min_x AND $4<d.max_x AND $5>=d.min_y AND $5<d.max_y AND $6>=d.min_z AND $6<d.max_z " +
		"AND (target.owner_user_id=$7 OR target.visibility='public' OR EXISTS(SELECT 1 FROM world_memberships m WHERE m.world_id=target.id AND m.user_id=$7)) " +
		"AND ((p.access_policy='world_access' AND (source.owner_user_id=d.owner_user_id OR source.visibility='public' OR EXISTS(SELECT 1 FROM world_memberships sm WHERE sm.world_id=source.id AND sm.user_id=d.owner_user_id))) OR EXISTS (" +
		"SELECT 1 FROM world_scene_entitlements e LEFT JOIN world_subscriptions sub ON sub.id=e.subscription_id " +
		"WHERE e.user_id=d.owner_user_id AND e.scene_package_id=p.id AND e.revoked_at IS NULL AND e.starts_at<=now() " +
		"AND (e.expires_at IS NULL OR e.expires_at>now()) AND (e.source_type<>'subscription' OR (" +
		"sub.id IS NOT NULL AND sub.status IN ('active','trialing') AND sub.current_period_start<=now() AND sub.current_period_end>now() " +
		"AND EXISTS(SELECT 1 FROM world_plan_scene_packages mapping WHERE mapping.world_id=sub.world_id AND mapping.plan_code=sub.plan_code AND mapping.scene_package_id=p.id))))) " +
		"ORDER BY d.id"
	rows, err := s.DB.QueryContext(ctx, query, position.GridID, position.RegionID, position.RegionHandle,
		position.X, position.Y, position.Z, userID)
	if err != nil { return SceneDeployment{}, fmt.Errorf("resolve scene deployment: %w", err) }
	defer rows.Close()
	matches := make([]SceneDeployment, 0, 2)
	for rows.Next() {
		item, scanErr := scanSceneDeployment(rows)
		if scanErr != nil { return SceneDeployment{}, fmt.Errorf("scan resolved scene deployment: %w", scanErr) }
		matches = append(matches, item)
		if len(matches) > 1 { return SceneDeployment{}, ErrSceneDeploymentAmbiguous }
	}
	if err := rows.Err(); err != nil { return SceneDeployment{}, fmt.Errorf("iterate scene deployment resolution: %w", err) }
	if len(matches) == 0 { return SceneDeployment{}, ErrSceneDeploymentNotFound }
	return matches[0], nil
}
