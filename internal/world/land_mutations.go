package world

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type LandMutationStore interface {
	LandRegionStore
	CreateLandParcel(ctx context.Context, userID, worldID string, regionX, regionY int32, in CreateLandParcelInput) (LandMutationResult, error)
	AllocateLandCells(ctx context.Context, userID, worldID string, regionX, regionY int32, in AllocateLandCellsInput) (LandMutationResult, error)
}

var (
	ErrLandForbidden = errors.New("land mutation forbidden")
	ErrLandRevisionConflict = errors.New("land region revision conflict")
	ErrInvalidLandMutation = errors.New("invalid land mutation")
)

type LandCellCoordinate struct {
	CellX int16 `json:"cell_x"`
	CellY int16 `json:"cell_y"`
}

type CreateLandParcelInput struct {
	ExpectedRevision int64 `json:"expected_revision"`
	Name string `json:"name"`
	Description string `json:"description"`
	Cells []LandCellCoordinate `json:"cells"`
}

type AllocateLandCellsInput struct {
	ExpectedRevision int64 `json:"expected_revision"`
	ParcelID string `json:"parcel_id"`
	Cells []LandCellCoordinate `json:"cells"`
}

type LandMutationResult struct {
	WorldID string `json:"world_id"`
	RegionX int32 `json:"region_x"`
	RegionY int32 `json:"region_y"`
	Revision int64 `json:"revision"`
	ParcelID string `json:"parcel_id"`
}

type landRegionUpdatedPayload struct {
	WorldID string `json:"world_id"`
	RegionX int32 `json:"region_x"`
	RegionY int32 `json:"region_y"`
	Revision int64 `json:"revision"`
	FetchRequired bool `json:"fetch_required"`
}

func validateLandMutationCells(expectedRevision int64, cells []LandCellCoordinate) error {
	if expectedRevision < 1 {
		return fmt.Errorf("%w: expected_revision must be positive", ErrInvalidLandMutation)
	}
	if len(cells) == 0 || len(cells) > 4096 {
		return fmt.Errorf("%w: cells must contain between 1 and 4096 coordinates", ErrInvalidLandMutation)
	}
	seen := make(map[LandCellCoordinate]struct{}, len(cells))
	for _, cell := range cells {
		if cell.CellX < 0 || cell.CellX > 63 || cell.CellY < 0 || cell.CellY > 63 {
			return fmt.Errorf("%w: cell coordinates must be between 0 and 63", ErrInvalidLandMutation)
		}
		if _, exists := seen[cell]; exists {
			return fmt.Errorf("%w: duplicate cell coordinate", ErrInvalidLandMutation)
		}
		seen[cell] = struct{}{}
	}
	return nil
}

func (s SQLLandStore) checkLandEditor(ctx context.Context, tx *sql.Tx, userID, worldID string) error {
	var authorizedWorldID string
	err := tx.QueryRowContext(ctx, `
		SELECT w.id::text
		FROM worlds w
		WHERE w.id = $1 AND (
			w.owner_user_id = $2 OR EXISTS(
				SELECT 1 FROM world_memberships m
				WHERE m.world_id = w.id AND m.user_id = $2
				  AND m.membership_role IN ('owner', 'admin', 'editor')
			)
		)
		FOR UPDATE OF w
	`, worldID, userID).Scan(&authorizedWorldID)
	if errors.Is(err, sql.ErrNoRows) { return ErrLandForbidden }
	if err != nil { return fmt.Errorf("check land editor permission: %w", err) }
	return nil
}

func (s SQLLandStore) CreateLandParcel(ctx context.Context, userID, worldID string, regionX, regionY int32, in CreateLandParcelInput) (LandMutationResult, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if in.Name == "" || len(in.Name) > 64 || len(in.Description) > 512 {
		return LandMutationResult{}, fmt.Errorf("%w: parcel name is required (max 64) and description must be at most 512", ErrInvalidLandMutation)
	}
	if err := validateLandMutationCells(in.ExpectedRevision, in.Cells); err != nil {
		return LandMutationResult{}, err
	}
	if _, err := s.GetLandRegion(ctx, userID, worldID, regionX, regionY); err != nil {
		return LandMutationResult{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return LandMutationResult{}, fmt.Errorf("begin parcel creation: %w", err) }
	defer tx.Rollback()
	if err := s.checkLandEditor(ctx, tx, userID, worldID); err != nil { return LandMutationResult{}, err }
	var revision int64
	if err := tx.QueryRowContext(ctx, `
		SELECT revision FROM world_land_regions
		WHERE world_id=$1 AND region_x=$2 AND region_y=$3 FOR UPDATE
	`, worldID, regionX, regionY).Scan(&revision); errors.Is(err, sql.ErrNoRows) {
		return LandMutationResult{}, ErrNotFound
	} else if err != nil {
		return LandMutationResult{}, fmt.Errorf("lock parcel region: %w", err)
	}
	if revision != in.ExpectedRevision { return LandMutationResult{}, ErrLandRevisionConflict }

	var parcelID string
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO world_land_parcels(world_id, region_x, region_y, name, description, owner_user_id)
		VALUES($1,$2,$3,$4,$5,$6) RETURNING id::text
	`, worldID, regionX, regionY, in.Name, in.Description, userID).Scan(&parcelID); err != nil {
		return LandMutationResult{}, fmt.Errorf("create land parcel: %w", err)
	}
	if err := reassignLandCells(ctx, tx, worldID, regionX, regionY, parcelID, in.Cells); err != nil {
		return LandMutationResult{}, err
	}
	if err := archiveEmptyLandParcels(ctx, tx, worldID, regionX, regionY, parcelID); err != nil {
		return LandMutationResult{}, err
	}
	newRevision, err := advanceLandRegionRevision(ctx, tx, worldID, regionX, regionY, revision)
	if err != nil { return LandMutationResult{}, err }
	publish, err := s.persistLandRegionUpdated(ctx, tx, userID, worldID, regionX, regionY, newRevision)
	if err != nil { return LandMutationResult{}, err }
	if err := tx.Commit(); err != nil { return LandMutationResult{}, fmt.Errorf("commit parcel creation: %w", err) }
	if publish != nil { publish() }
	return LandMutationResult{WorldID:worldID, RegionX:regionX, RegionY:regionY, Revision:newRevision, ParcelID:parcelID}, nil
}

func (s SQLLandStore) AllocateLandCells(ctx context.Context, userID, worldID string, regionX, regionY int32, in AllocateLandCellsInput) (LandMutationResult, error) {
	in.ParcelID = strings.TrimSpace(in.ParcelID)
	if !uuidPattern.MatchString(in.ParcelID) {
		return LandMutationResult{}, fmt.Errorf("%w: parcel_id must be a UUID", ErrInvalidLandMutation)
	}
	if err := validateLandMutationCells(in.ExpectedRevision, in.Cells); err != nil { return LandMutationResult{}, err }
	if _, err := s.GetLandRegion(ctx, userID, worldID, regionX, regionY); err != nil { return LandMutationResult{}, err }
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return LandMutationResult{}, fmt.Errorf("begin land allocation: %w", err) }
	defer tx.Rollback()
	if err := s.checkLandEditor(ctx, tx, userID, worldID); err != nil { return LandMutationResult{}, err }
	var revision int64
	if err := tx.QueryRowContext(ctx, `
		SELECT revision FROM world_land_regions
		WHERE world_id=$1 AND region_x=$2 AND region_y=$3 FOR UPDATE
	`, worldID, regionX, regionY).Scan(&revision); errors.Is(err, sql.ErrNoRows) {
		return LandMutationResult{}, ErrNotFound
	} else if err != nil {
		return LandMutationResult{}, fmt.Errorf("lock allocation region: %w", err)
	}
	if revision != in.ExpectedRevision { return LandMutationResult{}, ErrLandRevisionConflict }
	var targetExists bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM world_land_parcels
			WHERE id=$1 AND world_id=$2 AND region_x=$3 AND region_y=$4 AND archived_at IS NULL)
	`, in.ParcelID, worldID, regionX, regionY).Scan(&targetExists); err != nil {
		return LandMutationResult{}, fmt.Errorf("check target parcel: %w", err)
	}
	if !targetExists { return LandMutationResult{}, ErrNotFound }
	if err := reassignLandCells(ctx, tx, worldID, regionX, regionY, in.ParcelID, in.Cells); err != nil { return LandMutationResult{}, err }
	if err := archiveEmptyLandParcels(ctx, tx, worldID, regionX, regionY, in.ParcelID); err != nil { return LandMutationResult{}, err }
	newRevision, err := advanceLandRegionRevision(ctx, tx, worldID, regionX, regionY, revision)
	if err != nil { return LandMutationResult{}, err }
	publish, err := s.persistLandRegionUpdated(ctx, tx, userID, worldID, regionX, regionY, newRevision)
	if err != nil { return LandMutationResult{}, err }
	if err := tx.Commit(); err != nil { return LandMutationResult{}, fmt.Errorf("commit land allocation: %w", err) }
	if publish != nil { publish() }
	return LandMutationResult{WorldID:worldID, RegionX:regionX, RegionY:regionY, Revision:newRevision, ParcelID:in.ParcelID}, nil
}

func reassignLandCells(ctx context.Context, tx *sql.Tx, worldID string, regionX, regionY int32, parcelID string, cells []LandCellCoordinate) error {
	encoded, err := json.Marshal(cells)
	if err != nil { return fmt.Errorf("encode land cells: %w", err) }
	result, err := tx.ExecContext(ctx, `
		UPDATE world_land_cells AS c
		SET parcel_id=$4, updated_at=now()
		FROM jsonb_to_recordset($5::jsonb) AS x(cell_x smallint, cell_y smallint)
		WHERE c.world_id=$1 AND c.region_x=$2 AND c.region_y=$3
		  AND c.cell_x=x.cell_x AND c.cell_y=x.cell_y
	`, worldID, regionX, regionY, parcelID, string(encoded))
	if err != nil { return fmt.Errorf("reassign land cells: %w", err) }
	affected, err := result.RowsAffected()
	if err != nil { return fmt.Errorf("count reassigned land cells: %w", err) }
	if affected != int64(len(cells)) { return ErrLandRegionIntegrity }
	return nil
}

func archiveEmptyLandParcels(ctx context.Context, tx *sql.Tx, worldID string, regionX, regionY int32, keepParcelID string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE world_land_parcels p
		SET archived_at=now(), updated_at=now()
		WHERE p.world_id=$1 AND p.region_x=$2 AND p.region_y=$3
		  AND p.archived_at IS NULL AND p.id<>$4
		  AND NOT EXISTS(SELECT 1 FROM world_land_cells c WHERE c.parcel_id=p.id)
	`, worldID, regionX, regionY, keepParcelID)
	if err != nil { return fmt.Errorf("archive empty land parcels: %w", err) }
	return nil
}

func advanceLandRegionRevision(ctx context.Context, tx *sql.Tx, worldID string, regionX, regionY int32, expected int64) (int64, error) {
	var revision int64
	err := tx.QueryRowContext(ctx, `
		UPDATE world_land_regions SET revision=revision+1, updated_at=now()
		WHERE world_id=$1 AND region_x=$2 AND region_y=$3 AND revision=$4
		RETURNING revision
	`, worldID, regionX, regionY, expected).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) { return 0, ErrLandRevisionConflict }
	if err != nil { return 0, fmt.Errorf("advance land region revision: %w", err) }
	return revision, nil
}

func (s SQLLandStore) persistLandRegionUpdated(ctx context.Context, tx *sql.Tx, actorID, worldID string, regionX, regionY int32, revision int64) (func(), error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id::text FROM world_instances
		WHERE world_id=$1 AND status='running'
		ORDER BY id FOR UPDATE
	`, worldID)
	if err != nil { return nil, fmt.Errorf("list running instances for land event: %w", err) }
	instanceIDs := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil { _ = rows.Close(); return nil, fmt.Errorf("scan land event instance: %w", err) }
		instanceIDs = append(instanceIDs, id)
	}
	if err := rows.Err(); err != nil { _ = rows.Close(); return nil, fmt.Errorf("iterate land event instances: %w", err) }
	if err := rows.Close(); err != nil { return nil, fmt.Errorf("close land event instances: %w", err) }
	payload, err := json.Marshal(landRegionUpdatedPayload{WorldID:worldID,RegionX:regionX,RegionY:regionY,Revision:revision,FetchRequired:true})
	if err != nil { return nil, fmt.Errorf("encode land event: %w", err) }
	type pending struct { instanceID string; sequence int64 }
	events := make([]pending, 0, len(instanceIDs))
	for _, instanceID := range instanceIDs {
		sequence, err := nextEntitySequence(ctx, tx, instanceID)
		if err != nil {
			if errors.Is(err, ErrRuntimeAccess) { continue }
			return nil, fmt.Errorf("allocate land event sequence: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO world_instance_events(instance_id,sequence,event_type,actor_user_id,payload)
			VALUES($1,$2,'land.region.updated',$3,$4::jsonb)
		`, instanceID, sequence, actorID, string(payload)); err != nil {
			return nil, fmt.Errorf("persist land region event: %w", err)
		}
		events = append(events, pending{instanceID:instanceID,sequence:sequence})
	}
	return func() {
		if s.Hub == nil { return }
		for _, event := range events {
			s.Hub.publish(PresenceEvent{
				ProtocolVersion: runtimeProtocolVersion, Type:"land.region.updated",
				WorldInstanceID:event.instanceID, UserID:actorID, Sequence:event.sequence,
				Revision:revision, Payload:json.RawMessage(payload), At:time.Now().UTC(),
			})
		}
	}, nil
}
