package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrMemberNotFound = errors.New("world member not found")
	ErrMemberConflict = errors.New("world member already exists")
	ErrMemberForbidden = errors.New("caller cannot manage world members")
)

type Member struct {
	UserID string    `json:"user_id"`
	Role   string    `json:"role"`
	JoinedAt time.Time `json:"joined_at"`
}

type MemberStore interface {
	ListMembers(ctx context.Context, actorID, worldID string) ([]Member, error)
	AddMember(ctx context.Context, actorID, worldID, userID, role string) (Member, error)
	RemoveMember(ctx context.Context, actorID, worldID, userID string) error
}

func (s SQLStore) ListMembers(ctx context.Context, actorID, worldID string) ([]Member, error) {
	var allowed bool
	if err := s.DB.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM worlds w
			JOIN world_memberships actor ON actor.world_id = w.id AND actor.user_id = $2
			WHERE w.id = $1 AND actor.membership_role IN ('owner', 'admin')
		)
	`, worldID, actorID).Scan(&allowed); err != nil {
		return nil, fmt.Errorf("check member-list permission: %w", err)
	}
	if !allowed {
		var exists bool
		if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM worlds WHERE id = $1)", worldID).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists { return nil, ErrNotFound }
		return nil, ErrMemberForbidden
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT user_id::text, membership_role, created_at
		FROM world_memberships WHERE world_id = $1
		ORDER BY CASE membership_role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, created_at
	`, worldID)
	if err != nil { return nil, fmt.Errorf("list world members: %w", err) }
	defer rows.Close()
	members := make([]Member, 0)
	for rows.Next() {
		var member Member
		if err := rows.Scan(&member.UserID, &member.Role, &member.JoinedAt); err != nil { return nil, err }
		members = append(members, member)
	}
	if err := rows.Err(); err != nil { return nil, err }
	return members, nil
}

func (s SQLStore) AddMember(ctx context.Context, actorID, worldID, userID, role string) (Member, error) {
	role = strings.TrimSpace(role)
	if role != "admin" && role != "editor" && role != "resident" && role != "visitor" {
		return Member{}, errors.New("role must be admin, editor, resident or visitor")
	}
	var member Member
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO world_memberships(world_id, user_id, membership_role)
		SELECT w.id, target.id, $4
		FROM worlds w
		JOIN users target ON target.id = $3 AND target.status = 'active'
		JOIN world_memberships actor ON actor.world_id = w.id AND actor.user_id = $2
		WHERE w.id = $1 AND actor.membership_role IN ('owner', 'admin')
		  AND (actor.membership_role = 'owner' OR $4 <> 'admin')
		  AND w.owner_user_id <> target.id
		RETURNING user_id::text, membership_role, created_at
	`, worldID, actorID, userID, role).Scan(&member.UserID, &member.Role, &member.JoinedAt)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if checkErr := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM worlds WHERE id = $1)", worldID).Scan(&exists); checkErr != nil { return Member{}, checkErr }
		if !exists { return Member{}, ErrNotFound }
		var actorRole string
		if checkErr := s.DB.QueryRowContext(ctx, `SELECT membership_role FROM world_memberships WHERE world_id=$1 AND user_id=$2`, worldID, actorID).Scan(&actorRole); checkErr != nil && !errors.Is(checkErr, sql.ErrNoRows) { return Member{}, checkErr }
		if actorRole != "owner" && actorRole != "admin" { return Member{}, ErrMemberForbidden }
		if actorRole == "admin" && role == "admin" { return Member{}, ErrMemberForbidden }
		return Member{}, ErrMemberNotFound
	}
	if err != nil {
		var pgErr interface{ SQLState() string }
		if errors.As(err, &pgErr) && pgErr.SQLState() == "23505" { return Member{}, ErrMemberConflict }
		if errors.As(err, &pgErr) && pgErr.SQLState() == "23503" { return Member{}, ErrMemberNotFound }
		return Member{}, fmt.Errorf("add world member: %w", err)
	}
	return member, nil
}

func (s SQLStore) RemoveMember(ctx context.Context, actorID, worldID, userID string) error {
	result, err := s.DB.ExecContext(ctx, `
		DELETE FROM world_memberships target
		USING worlds w, world_memberships actor
		WHERE target.world_id = w.id AND target.world_id = $1 AND target.user_id = $3
		  AND actor.world_id = w.id AND actor.user_id = $2
		  AND actor.membership_role IN ('owner', 'admin')
		  AND (actor.membership_role = 'owner' OR target.membership_role NOT IN ('owner', 'admin'))
		  AND target.membership_role <> 'owner'
	`, worldID, actorID, userID)
	if err != nil { return fmt.Errorf("remove world member: %w", err) }
	count, err := result.RowsAffected()
	if err != nil { return err }
	if count == 0 {
		var exists bool
		if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM worlds WHERE id = $1)", worldID).Scan(&exists); err != nil { return err }
		if !exists { return ErrNotFound }
		var actorRole string
		if err := s.DB.QueryRowContext(ctx, `SELECT membership_role FROM world_memberships WHERE world_id=$1 AND user_id=$2`, worldID, actorID).Scan(&actorRole); err != nil && !errors.Is(err, sql.ErrNoRows) { return err }
		if actorRole != "owner" && actorRole != "admin" { return ErrMemberForbidden }
		if actorRole == "admin" {
			var targetRole string
			if err := s.DB.QueryRowContext(ctx, `SELECT membership_role FROM world_memberships WHERE world_id=$1 AND user_id=$2`, worldID, userID).Scan(&targetRole); err != nil && !errors.Is(err, sql.ErrNoRows) { return err }
			if targetRole == "admin" { return ErrMemberForbidden }
		}
		return ErrMemberNotFound
	}
	return nil
}
