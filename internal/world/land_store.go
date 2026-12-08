package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var ErrLandRegionIntegrity = errors.New("land region allocation is incomplete or inconsistent")

type LandRegionStore interface {
	GetLandRegion(ctx context.Context, userID, worldID string, regionX, regionY int32) (LandRegionSnapshot, error)
}

type SQLLandStore struct {
	DB *sql.DB
	Hub *PresenceHub
}

type LandParcel struct {
	ID string `json:"id"`
	Name string `json:"name"`
	Description string `json:"description"`
	OwnerUserID *string `json:"owner_user_id,omitempty"`
	OwnerGroupID *string `json:"owner_group_id,omitempty"`
	IsPublic bool `json:"is_public"`
	AllowBuild bool `json:"allow_build"`
	AllowObjectEntry bool `json:"allow_object_entry"`
	AllowScripts bool `json:"allow_scripts"`
	AllowTerraform bool `json:"allow_terraform"`
	AllowFly bool `json:"allow_fly"`
	AllowDamage bool `json:"allow_damage"`
	RestrictPush bool `json:"restrict_push"`
	UsedLandImpact int64 `json:"used_land_impact"`
	ForSale bool `json:"for_sale"`
	SalePrice int64 `json:"sale_price"`
	LandingCellX *int16 `json:"landing_cell_x,omitempty"`
	LandingCellY *int16 `json:"landing_cell_y,omitempty"`
	LandingYaw float64 `json:"landing_yaw"`
}

type LandCell struct {
	CellX int16 `json:"cell_x"`
	CellY int16 `json:"cell_y"`
	ParcelID string `json:"parcel_id"`
}

type LandRegionSnapshot struct {
	WorldID string `json:"world_id"`
	RegionX int32 `json:"region_x"`
	RegionY int32 `json:"region_y"`
	Revision int64 `json:"revision"`
	LandImpactCapacity int64 `json:"land_impact_capacity"`
	ObjectBonus float64 `json:"object_bonus"`
	Parcels []LandParcel `json:"parcels"`
	Cells []LandCell `json:"cells"`
}

// GetLandRegion lazily initializes an unallocated region as one private-to-owner
// default parcel covering all 4,096 4m x 4m cells. Region and cell allocation
// are created in one transaction, so concurrent first reads cannot create
// overlapping or partially initialized land.
func (s SQLLandStore) GetLandRegion(ctx context.Context, userID, worldID string, regionX, regionY int32) (LandRegionSnapshot, error) {
	if s.DB == nil {
		return LandRegionSnapshot{}, errors.New("land database is not configured")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return LandRegionSnapshot{}, fmt.Errorf("begin land region read: %w", err)
	}
	defer tx.Rollback()

	var worldOwnerID string
	err = tx.QueryRowContext(ctx, `
		SELECT w.owner_user_id::text
		FROM worlds w
		WHERE w.id = $1 AND (
			w.owner_user_id = $2 OR
			EXISTS (
				SELECT 1 FROM world_memberships m
				WHERE m.world_id = w.id AND m.user_id = $2
				  AND (w.lifecycle_state = 'active' OR m.membership_role IN ('owner', 'admin'))
			) OR
			(w.visibility = 'public' AND w.lifecycle_state = 'active')
		)
	`, worldID, userID).Scan(&worldOwnerID)
	if errors.Is(err, sql.ErrNoRows) {
		return LandRegionSnapshot{}, ErrNotFound
	}
	if err != nil {
		return LandRegionSnapshot{}, fmt.Errorf("authorize land region read: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO world_land_regions(world_id, region_x, region_y)
		VALUES($1, $2, $3)
		ON CONFLICT(world_id, region_x, region_y) DO NOTHING
	`, worldID, regionX, regionY); err != nil {
		return LandRegionSnapshot{}, fmt.Errorf("ensure land region: %w", err)
	}

	var result LandRegionSnapshot
	result.WorldID, result.RegionX, result.RegionY = worldID, regionX, regionY
	err = tx.QueryRowContext(ctx, `
		SELECT revision, land_impact_capacity, object_bonus
		FROM world_land_regions
		WHERE world_id = $1 AND region_x = $2 AND region_y = $3
		FOR UPDATE
	`, worldID, regionX, regionY).Scan(&result.Revision, &result.LandImpactCapacity, &result.ObjectBonus)
	if err != nil {
		return LandRegionSnapshot{}, fmt.Errorf("lock land region: %w", err)
	}

	var cellCount, activeParcelCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM world_land_cells
		WHERE world_id = $1 AND region_x = $2 AND region_y = $3
	`, worldID, regionX, regionY).Scan(&cellCount); err != nil {
		return LandRegionSnapshot{}, fmt.Errorf("count land cells: %w", err)
	}
	if cellCount == 0 {
		if err := tx.QueryRowContext(ctx, `
			SELECT count(*) FROM world_land_parcels
			WHERE world_id = $1 AND region_x = $2 AND region_y = $3 AND archived_at IS NULL
		`, worldID, regionX, regionY).Scan(&activeParcelCount); err != nil {
			return LandRegionSnapshot{}, fmt.Errorf("count default land parcels: %w", err)
		}
		if activeParcelCount != 0 {
			return LandRegionSnapshot{}, ErrLandRegionIntegrity
		}
		var defaultParcelID string
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO world_land_parcels(world_id, region_x, region_y, name, owner_user_id)
			VALUES($1, $2, $3, 'Land', $4)
			RETURNING id::text
		`, worldID, regionX, regionY, worldOwnerID).Scan(&defaultParcelID); err != nil {
			return LandRegionSnapshot{}, fmt.Errorf("create default land parcel: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO world_land_cells(world_id, region_x, region_y, cell_x, cell_y, parcel_id)
			SELECT $1, $2, $3, x::smallint, y::smallint, $4
			FROM generate_series(0, 63) AS x
			CROSS JOIN generate_series(0, 63) AS y
		`, worldID, regionX, regionY, defaultParcelID); err != nil {
			return LandRegionSnapshot{}, fmt.Errorf("initialize default land cells: %w", err)
		}
		cellCount = 4096
	}
	if cellCount != 4096 {
		return LandRegionSnapshot{}, ErrLandRegionIntegrity
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT id::text, name, description, owner_user_id::text, owner_group_id::text,
		       is_public, allow_build, allow_object_entry, allow_scripts, allow_terraform,
		       allow_fly, allow_damage, restrict_push, used_land_impact, for_sale,
		       sale_price, landing_cell_x, landing_cell_y, landing_yaw
		FROM world_land_parcels
		WHERE world_id = $1 AND region_x = $2 AND region_y = $3 AND archived_at IS NULL
		ORDER BY created_at, id
	`, worldID, regionX, regionY)
	if err != nil {
		return LandRegionSnapshot{}, fmt.Errorf("query land parcels: %w", err)
	}
	result.Parcels = make([]LandParcel, 0)
	for rows.Next() {
		var parcel LandParcel
		var ownerUserID, ownerGroupID sql.NullString
		var landingX, landingY sql.NullInt64
		if err := rows.Scan(&parcel.ID, &parcel.Name, &parcel.Description, &ownerUserID, &ownerGroupID,
			&parcel.IsPublic, &parcel.AllowBuild, &parcel.AllowObjectEntry, &parcel.AllowScripts,
			&parcel.AllowTerraform, &parcel.AllowFly, &parcel.AllowDamage, &parcel.RestrictPush,
			&parcel.UsedLandImpact, &parcel.ForSale, &parcel.SalePrice, &landingX, &landingY, &parcel.LandingYaw); err != nil {
			_ = rows.Close()
			return LandRegionSnapshot{}, fmt.Errorf("scan land parcel: %w", err)
		}
		if ownerUserID.Valid { value := ownerUserID.String; parcel.OwnerUserID = &value }
		if ownerGroupID.Valid { value := ownerGroupID.String; parcel.OwnerGroupID = &value }
		if landingX.Valid { value := int16(landingX.Int64); parcel.LandingCellX = &value }
		if landingY.Valid { value := int16(landingY.Int64); parcel.LandingCellY = &value }
		result.Parcels = append(result.Parcels, parcel)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return LandRegionSnapshot{}, fmt.Errorf("iterate land parcels: %w", err)
	}
	if err := rows.Close(); err != nil {
		return LandRegionSnapshot{}, fmt.Errorf("close land parcels: %w", err)
	}
	if len(result.Parcels) == 0 {
		return LandRegionSnapshot{}, ErrLandRegionIntegrity
	}

	cellRows, err := tx.QueryContext(ctx, `
		SELECT cell_x, cell_y, parcel_id::text
		FROM world_land_cells
		WHERE world_id = $1 AND region_x = $2 AND region_y = $3
		ORDER BY cell_y, cell_x
	`, worldID, regionX, regionY)
	if err != nil {
		return LandRegionSnapshot{}, fmt.Errorf("query land cell allocation: %w", err)
	}
	result.Cells = make([]LandCell, 0, 4096)
	for cellRows.Next() {
		var cell LandCell
		if err := cellRows.Scan(&cell.CellX, &cell.CellY, &cell.ParcelID); err != nil {
			_ = cellRows.Close()
			return LandRegionSnapshot{}, fmt.Errorf("scan land cell: %w", err)
		}
		result.Cells = append(result.Cells, cell)
	}
	if err := cellRows.Err(); err != nil {
		_ = cellRows.Close()
		return LandRegionSnapshot{}, fmt.Errorf("iterate land cells: %w", err)
	}
	if err := cellRows.Close(); err != nil {
		return LandRegionSnapshot{}, fmt.Errorf("close land cells: %w", err)
	}
	if len(result.Cells) != 4096 {
		return LandRegionSnapshot{}, ErrLandRegionIntegrity
	}
	if err := tx.Commit(); err != nil {
		return LandRegionSnapshot{}, fmt.Errorf("commit land region read: %w", err)
	}
	return result, nil
}
