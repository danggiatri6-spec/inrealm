package authorization

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type Authorizer interface {
	Allows(ctx context.Context, userID, worldID string, capability Capability) (bool, error)
}

type SQLAuthorizer struct {
	DB *sql.DB
}

// Allows evaluates the current world lifecycle, membership role, product profile,
// and any explicit resource-scoped grant. Grants may elevate a member only within
// the capabilities supported by that world product; they cannot bypass lifecycle
// restrictions or transfer ownership.
func (a SQLAuthorizer) Allows(ctx context.Context, userID, worldID string, capability Capability) (bool, error) {
	var worldType, lifecycle, visibility string
	var role sql.NullString
	err := a.DB.QueryRowContext(ctx, `
		SELECT w.world_type, w.lifecycle_state, w.visibility, m.membership_role
		FROM worlds w
		LEFT JOIN world_memberships m
		  ON m.world_id = w.id AND m.user_id = $2
		WHERE w.id = $1
	`, worldID, userID).Scan(&worldType, &lifecycle, &visibility, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load world authorization context: %w", err)
	}
	if !role.Valid && (visibility != "public" || lifecycle != "active") {
		return false, nil
	}
	if lifecycle != "active" && (!role.Valid || (Role(role.String) != RoleOwner && Role(role.String) != RoleAdmin)) {
		return false, nil
	}

	effectiveRole := RoleVisitor
	if role.Valid {
		effectiveRole = Role(role.String)
	}
	if Allows(worldType, effectiveRole, capability) {
		return true, nil
	}

	// Explicit grants are additive only for capabilities supported by the
	// product profile. They never grant ownership transfer or override state.
	if capability == OwnershipTransfer || !supportsCapability(worldType, capability) {
		return false, nil
	}
	if !role.Valid {
		return false, nil
	}
	var granted bool
	err = a.DB.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM authorization_grants
			WHERE subject_user_id = $1
			  AND resource_type = 'world'
			  AND resource_id = $2
			  AND capability = $3
		)
	`, userID, worldID, string(capability)).Scan(&granted)
	if err != nil {
		return false, fmt.Errorf("load explicit capability grant: %w", err)
	}
	return granted, nil
}

func supportsCapability(worldType string, capability Capability) bool {
	for _, candidate := range CapabilitiesFor(worldType, RoleOwner) {
		if candidate == capability {
			return true
		}
	}
	return false
}

