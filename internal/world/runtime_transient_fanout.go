package world

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	runtimeTransientChannel = "inrealm_runtime_transient"
	maxRuntimeTransientBytes = 7900
)

// RuntimeTransientFanout carries high-frequency presence and avatar frames
// between backend processes. These messages are deliberately not persisted in
// world_instance_events.
type RuntimeTransientFanout interface {
	Publish(context.Context, PresenceEvent) error
	Run(context.Context) error
}

type PostgresRuntimeTransientFanout struct {
	DSN string
	Hub *PresenceHub
	NodeID string
	Ready chan<- struct{}
	pool *pgxpool.Pool
}

func (f *PostgresRuntimeTransientFanout) Run(ctx context.Context) error {
	if f == nil || strings.TrimSpace(f.DSN) == "" || f.Hub == nil {
		return errors.New("runtime transient fanout requires a database DSN and presence hub")
	}
	if f.NodeID == "" {
		f.NodeID = fmt.Sprintf("runtime-%d", time.Now().UnixNano())
	}
	pool, err := pgxpool.New(ctx, f.DSN)
	if err != nil {
		return fmt.Errorf("create runtime transient publisher pool: %w", err)
	}
	f.pool = pool
	defer func() { pool.Close(); f.pool = nil }()
	conn, err := pgx.Connect(ctx, f.DSN)
	if err != nil {
		return fmt.Errorf("connect runtime transient listener: %w", err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "LISTEN "+runtimeTransientChannel); err != nil {
		return fmt.Errorf("listen for runtime transient events: %w", err)
	}
	if f.Ready != nil {
		close(f.Ready)
	}
	for {
		notification, err := conn.WaitForNotification(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("wait for runtime transient event: %w", err)
		}
		if len(notification.Payload) > maxRuntimeTransientBytes {
			continue
		}
		var event PresenceEvent
		if err := json.Unmarshal([]byte(notification.Payload), &event); err != nil {
			continue
		}
		if !validRuntimeTransientEvent(event) || event.OriginNodeID == f.NodeID {
			continue
		}
		f.Hub.publishRemoteTransient(event)
	}
}

func (f *PostgresRuntimeTransientFanout) Publish(ctx context.Context, event PresenceEvent) error {
	if f == nil || strings.TrimSpace(f.DSN) == "" || f.Hub == nil {
		return errors.New("runtime transient fanout is not configured")
	}
	if !validRuntimeTransientEvent(event) {
		return errors.New("unsupported runtime transient event")
	}
	event.OriginNodeID = f.NodeID
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode runtime transient event: %w", err)
	}
	if len(payload) > maxRuntimeTransientBytes {
		return errors.New("runtime transient event exceeds PostgreSQL notification payload limit")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if f.pool == nil {
		return errors.New("runtime transient publisher is not ready")
	}
	if _, err := f.pool.Exec(ctx, "SELECT pg_notify($1, $2)", runtimeTransientChannel, string(payload)); err != nil {
		f.Hub.publishRemoteTransient(event)
		return fmt.Errorf("publish runtime transient event: %w", err)
	}
	// Deliver locally after PostgreSQL accepted the notification. The listener
	// skips this process's own origin to avoid duplicate local frames.
	f.Hub.publishRemoteTransient(event)
	return nil
}

func validRuntimeTransientEvent(event PresenceEvent) bool {
	if event.ProtocolVersion != runtimeProtocolVersion || !uuidPattern.MatchString(event.WorldInstanceID) {
		return false
	}
	switch event.Type {
	case "presence.joined", "presence.left":
		return event.SessionID != "" && event.UserID != ""
	case "avatar.state":
		return event.SessionID != "" && event.UserID != "" && event.Sequence > 0 && len(event.Payload) > 0
	default:
		return false
	}
}
