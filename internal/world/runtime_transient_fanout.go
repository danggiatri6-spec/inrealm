package world

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	runtimeTransientChannel = "inrealm_runtime_transient"
	maxRuntimeTransientBytes = 7900
	runtimeTransientSnapshotBatchSize = 128
)

// RuntimeTransientFanout carries ephemeral session presence between backend
// processes. Avatar transforms and locomotion are outside the InRealm runtime.
type RuntimeTransientFanout interface {
	Publish(context.Context, PresenceEvent) error
	Run(context.Context) error
}

type PostgresRuntimeTransientFanout struct {
	DSN string
	Hub *PresenceHub
	NodeID string
	Ready chan<- struct{}
	poolMu sync.RWMutex
	pool *pgxpool.Pool
}

func (f *PostgresRuntimeTransientFanout) Run(ctx context.Context) error {
	if f == nil || strings.TrimSpace(f.DSN) == "" || f.Hub == nil {
		return errors.New("runtime transient fanout requires a database DSN and presence hub")
	}
	if f.NodeID == "" {
		var nodeNonce [16]byte
		if _, err := rand.Read(nodeNonce[:]); err != nil {
			return fmt.Errorf("generate transient fanout node ID: %w", err)
		}
		f.NodeID = "runtime-" + hex.EncodeToString(nodeNonce[:])
	}
	pool, err := pgxpool.New(ctx, f.DSN)
	if err != nil {
		return fmt.Errorf("create runtime transient publisher pool: %w", err)
	}
	f.poolMu.Lock()
	f.pool = pool
	f.poolMu.Unlock()
	defer func() {
		f.poolMu.Lock()
		f.pool = nil
		f.poolMu.Unlock()
		pool.Close()
	}()

	ready := false
	retryDelay := 250 * time.Millisecond
	const maxRetryDelay = 10 * time.Second
	for {
		err := f.listen(ctx, func() {
			if !ready && f.Ready != nil {
				close(f.Ready)
			}
			ready = true
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			return nil
		}
		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			if !timer.Stop() { <-timer.C }
			return ctx.Err()
		case <-timer.C:
		}
		retryDelay *= 2
		if retryDelay > maxRetryDelay {
			retryDelay = maxRetryDelay
		}
	}
}

func (f *PostgresRuntimeTransientFanout) listen(ctx context.Context, onReady func()) error {
	config, err := pgx.ParseConfig(f.DSN)
	if err != nil {
		return fmt.Errorf("parse runtime transient listener config: %w", err)
	}
	config.RuntimeParams["application_name"] = "inrealm-transient-" + f.NodeID
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return fmt.Errorf("connect runtime transient listener: %w", err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "LISTEN "+runtimeTransientChannel); err != nil {
		return fmt.Errorf("listen for runtime transient events: %w", err)
	}
	// LISTEN/NOTIFY is not durable. Re-advertise this process's currently
	// connected members after every successful listener (re)connection so
	// peers can rebuild presence they may have missed during an outage.
	if err := f.publishLocalSnapshot(ctx); err != nil {
		return fmt.Errorf("publish local presence snapshot after listener ready: %w", err)
	}
	onReady()
	for {
		notification, err := conn.WaitForNotification(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("wait for runtime transient event: %w", err)
		}
		if err := f.handleNotification(ctx, notification.Payload); err != nil {
			return err
		}
	}
}

func (f *PostgresRuntimeTransientFanout) handleNotification(ctx context.Context, payload string) error {
	if len(payload) > maxRuntimeTransientBytes {
		return nil
	}
	var event PresenceEvent
	if err := json.Unmarshal([]byte(payload), &event); err != nil {
		return nil
	}
	if !validRuntimeTransientEvent(event) || event.OriginNodeID == f.NodeID {
		return nil
	}
	if event.TargetNodeID != "" && event.TargetNodeID != f.NodeID {
		return nil
	}
	if event.Type == "presence.snapshot.request" {
		for _, snapshotEvent := range f.Hub.localSnapshotEvents(event.WorldInstanceID) {
			snapshotEvent.TargetNodeID = event.OriginNodeID
			if err := f.Publish(ctx, snapshotEvent); err != nil {
				return fmt.Errorf("reply to remote presence snapshot request: %w", err)
			}
		}
		return nil
	}
	f.Hub.publishRemoteTransient(event)
	return nil
}

// NotificationQueueUsage reports PostgreSQL's shared NOTIFY queue usage as
// a fraction in [0, 1]. It is an instantaneous database-wide gauge, not a
// per-node counter. Metrics adapters can sample it periodically and alert on
// sustained growth; the method intentionally does not add a polling goroutine.
func (f *PostgresRuntimeTransientFanout) NotificationQueueUsage(ctx context.Context) (float64, error) {
	if f == nil {
		return 0, errors.New("runtime transient fanout is not configured")
	}
	f.poolMu.RLock()
	defer f.poolMu.RUnlock()
	if f.pool == nil {
		return 0, errors.New("runtime transient publisher is not ready")
	}
	var usage float64
	if err := f.pool.QueryRow(ctx, "SELECT pg_notification_queue_usage()").Scan(&usage); err != nil {
		return 0, fmt.Errorf("read PostgreSQL notification queue usage: %w", err)
	}
	if usage < 0 || usage > 1 {
		return 0, fmt.Errorf("PostgreSQL notification queue usage out of range: %f", usage)
	}
	return usage, nil
}

func (f *PostgresRuntimeTransientFanout) Publish(ctx context.Context, event PresenceEvent) error {
	return f.publishNotification(ctx, event)
}

// publishLocalSnapshot advertises only this process's connected session members.
func (f *PostgresRuntimeTransientFanout) publishLocalSnapshot(ctx context.Context) error {
	if f == nil || f.Hub == nil {
		return errors.New("runtime transient fanout is not configured")
	}
	return f.Hub.localSnapshotEventsAllBatched(runtimeTransientSnapshotBatchSize, func(events []PresenceEvent) error {
		for _, event := range events {
			if err := f.publishNotification(ctx, event); err != nil {
				return err
			}
		}
		return nil
	})
}

func (f *PostgresRuntimeTransientFanout) publishNotification(ctx context.Context, event PresenceEvent) error {
	if f == nil || strings.TrimSpace(f.DSN) == "" || f.Hub == nil {
		return errors.New("runtime transient fanout is not configured")
	}
	if !validRuntimeTransientEvent(event) {
		return errors.New("unsupported runtime transient event")
	}
	event.OriginNodeID = f.NodeID
	payload, err := json.Marshal(event)
	if err != nil { return fmt.Errorf("encode runtime transient event: %w", err) }
	if len(payload) > maxRuntimeTransientBytes { return errors.New("runtime transient event exceeds PostgreSQL notification payload limit") }
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	f.poolMu.RLock()
	defer f.poolMu.RUnlock()
	if f.pool == nil { return errors.New("runtime transient publisher is not ready") }
	if _, err := f.pool.Exec(ctx, "SELECT pg_notify($1, $2)", runtimeTransientChannel, string(payload)); err != nil {
		return fmt.Errorf("publish runtime transient event: %w", err)
	}
	return nil
}

func validRuntimeTransientEvent(event PresenceEvent) bool {
	if event.ProtocolVersion != runtimeProtocolVersion || !uuidPattern.MatchString(event.WorldInstanceID) {
		return false
	}
	switch event.Type {
	case "presence.joined", "presence.left", "presence.heartbeat", "presence.snapshot.request":
		return event.SessionID != "" && event.UserID != ""
	default:
		return false
	}
}
