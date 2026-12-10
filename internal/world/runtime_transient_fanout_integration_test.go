package world

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestPostgresTransientFanoutNotificationQueueUsage(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fanout := &PostgresRuntimeTransientFanout{DSN: dsn, Hub: NewPresenceHub(), NodeID: "queue-usage-test"}
	ready := make(chan struct{})
	fanout.Ready = ready
	runErr := make(chan error, 1)
	go func() { runErr <- fanout.Run(ctx) }()
	select {
	case <-ready:
	case err := <-runErr: t.Fatalf("start transient fanout: %v", err)
	case <-ctx.Done(): t.Fatal("transient fanout did not become ready")
	}
	usage, err := fanout.NotificationQueueUsage(ctx)
	if err != nil { t.Fatalf("read notification queue usage: %v", err) }
	if usage < 0 || usage > 1 { t.Fatalf("notification queue usage outside [0,1]: %f", usage) }
}

func TestPostgresTransientFanoutHydratesRemotePresenceSnapshot(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	instanceID := "44444444-4444-4444-8444-444444444444"
	sessionID := "55555555-5555-4555-8555-555555555555"
	userID := "66666666-6666-4666-8666-666666666666"
	hubA, hubB := NewPresenceHub(), NewPresenceHub()
	readyA, readyB := make(chan struct{}), make(chan struct{})
	fanoutA := &PostgresRuntimeTransientFanout{DSN: dsn, Hub: hubA, NodeID: "presence-snapshot-node-a", Ready: readyA}
	fanoutB := &PostgresRuntimeTransientFanout{DSN: dsn, Hub: hubB, NodeID: "presence-snapshot-node-b", Ready: readyB}
	errA, errB := make(chan error, 1), make(chan error, 1)
	go func() { errA <- fanoutA.Run(ctx) }()
	go func() { errB <- fanoutB.Run(ctx) }()
	for name, ready := range map[string]<-chan struct{}{"node A": readyA, "node B": readyB} {
		select {
		case <-ready:
		case err := <-func() <-chan error { if name == "node A" { return errA }; return errB }():
			t.Fatalf("%s listener failed: %v", name, err)
		case <-ctx.Done(): t.Fatalf("%s listener did not become ready", name)
		}
	}

	joinedAt := time.Now().UTC()
	member := &presenceClient{
		principal: PresencePrincipal{WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID},
		joinedAt: joinedAt,
		lastSeenAt: joinedAt,
	}
	hubB.mu.Lock()
	hubB.instances[instanceID] = map[string]*presenceClient{sessionID: member}
	hubB.mu.Unlock()

	request := PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "presence.snapshot.request", WorldInstanceID: instanceID,
		SessionID: "77777777-7777-4777-8777-777777777777", UserID: "88888888-8888-4888-8888-888888888888",
		At: time.Now().UTC(),
	}
	if err := fanoutA.Publish(ctx, request); err != nil { t.Fatalf("request remote snapshot: %v", err) }

	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		hubA.mu.Lock()
		presence, hasPresence := hubA.presenceEvents[instanceID][sessionID]
		hubA.mu.Unlock()
		if hasPresence && presence.Type == "presence.joined" && presence.UserID == userID { break }
		select {
		case <-ticker.C:
		case err := <-errA: t.Fatalf("node A listener stopped: %v", err)
		case err := <-errB: t.Fatalf("node B listener stopped: %v", err)
		case <-deadline.C: t.Fatal("requesting node did not hydrate remote session presence")
		case <-ctx.Done(): t.Fatalf("context ended before snapshot hydration: %v", ctx.Err())
		}
	}

	heartbeatAt := time.Now().UTC()
	if err := fanoutB.Publish(ctx, PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "presence.heartbeat",
		WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID, At: heartbeatAt,
	}); err != nil { t.Fatalf("publish remote heartbeat: %v", err) }
	for {
		hubA.mu.Lock()
		presence := hubA.presenceEvents[instanceID][sessionID]
		hubA.mu.Unlock()
		if presence.Type == "presence.joined" && presence.At.Equal(heartbeatAt) { break }
		select {
		case <-ticker.C:
		case <-deadline.C: t.Fatal("requesting node did not receive remote heartbeat")
		case err := <-errA: t.Fatalf("node A listener stopped: %v", err)
		case err := <-errB: t.Fatalf("node B listener stopped: %v", err)
		case <-ctx.Done(): t.Fatalf("context ended before heartbeat delivery: %v", ctx.Err())
		}
	}
	hubA.expireRemotePresence(heartbeatAt.Add(remotePresenceLease + time.Second))
	hubA.mu.Lock()
	expired := hubA.presenceEvents[instanceID][sessionID]
	hubA.mu.Unlock()
	if expired.Type != "presence.left" { t.Fatalf("remote heartbeat lease did not expire member: %+v", expired) }
}
