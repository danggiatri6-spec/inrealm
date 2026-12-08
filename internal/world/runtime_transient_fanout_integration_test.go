package world

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestPostgresTransientFanoutDeliversAvatarStateAcrossNodes(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	hubA := NewPresenceHub()
	hubB := NewPresenceHub()
	readyA := make(chan struct{})
	readyB := make(chan struct{})
	fanoutA := &PostgresRuntimeTransientFanout{DSN: dsn, Hub: hubA, NodeID: "test-node-a", Ready: readyA}
	fanoutB := &PostgresRuntimeTransientFanout{DSN: dsn, Hub: hubB, NodeID: "test-node-b", Ready: readyB}
	errA := make(chan error, 1)
	errB := make(chan error, 1)
	go func() { errA <- fanoutA.Run(ctx) }()
	go func() { errB <- fanoutB.Run(ctx) }()

	select {
	case <-readyA:
	case err := <-errA:
		t.Fatalf("start node A transient listener: %v", err)
	case <-ctx.Done():
		t.Fatal("node A transient listener did not become ready")
	}
	select {
	case <-readyB:
	case err := <-errB:
		t.Fatalf("start node B transient listener: %v", err)
	case <-ctx.Done():
		t.Fatal("node B transient listener did not become ready")
	}

	event := PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion,
		Type: "avatar.state",
		WorldInstanceID: "11111111-1111-4111-8111-111111111111",
		SessionID: "22222222-2222-4222-8222-222222222222",
		UserID: "33333333-3333-4333-8333-333333333333",
		Sequence: 7,
		At: time.Now().UTC(),
		Payload: []byte(`{"position":[1,2,3],"rotation":[0,0,0,1],"motion_state":"walk","grounded":true}`),
	}
	if err := fanoutA.Publish(ctx, event); err != nil {
		t.Fatalf("publish avatar state from node A: %v", err)
	}

	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		hubB.mu.Lock()
		received, ok := hubB.avatarStates[event.WorldInstanceID][event.SessionID]
		hubB.mu.Unlock()
		if ok {
			if received.Sequence != event.Sequence || received.UserID != event.UserID || received.Type != event.Type {
				t.Fatalf("node B received unexpected avatar state: %+v", received)
			}
			break
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("node B did not receive node A avatar state through PostgreSQL NOTIFY")
		case err := <-errB:
			t.Fatalf("node B transient listener stopped: %v", err)
		case <-ctx.Done():
			t.Fatalf("context ended before cross-node delivery: %v", ctx.Err())
		}
	}

	// The sender's event must remain ephemeral and must not create a durable
	// world_instance_events record. The test uses a synthetic instance UUID and
	// only exercises the transient notification channel.
}
