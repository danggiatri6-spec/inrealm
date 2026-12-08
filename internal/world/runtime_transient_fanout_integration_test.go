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

func TestPostgresTransientFanoutHydratesRemotePresenceSnapshot(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	instanceID := "44444444-4444-4444-8444-444444444444"
	hubA, hubB := NewPresenceHub(), NewPresenceHub()
	readyA, readyB := make(chan struct{}), make(chan struct{})
	fanoutA := &PostgresRuntimeTransientFanout{DSN: dsn, Hub: hubA, NodeID: "snapshot-node-a", Ready: readyA}
	fanoutB := &PostgresRuntimeTransientFanout{DSN: dsn, Hub: hubB, NodeID: "snapshot-node-b", Ready: readyB}
	errA, errB := make(chan error, 1), make(chan error, 1)
	go func() { errA <- fanoutA.Run(ctx) }()
	go func() { errB <- fanoutB.Run(ctx) }()
	for name, ready := range map[string]<-chan struct{}{"node A": readyA, "node B": readyB} {
		select {
		case <-ready:
		case err := <-func() <-chan error { if name == "node A" { return errA }; return errB }():
			t.Fatalf("%s listener failed: %v", name, err)
		case <-ctx.Done():
			t.Fatalf("%s listener did not become ready", name)
		}
	}

	remote := &presenceClient{
		principal: PresencePrincipal{WorldInstanceID: instanceID, SessionID: "55555555-5555-4555-8555-555555555555", UserID: "66666666-6666-4666-8666-666666666666"},
		joinedAt: time.Now().UTC(),
	}
	avatar := PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "avatar.state", WorldInstanceID: instanceID,
		SessionID: remote.principal.SessionID, UserID: remote.principal.UserID, Sequence: 19,
		At: time.Now().UTC(),
		Payload: []byte(`{"position":[4,5,6],"rotation":[0,0,0,1],"motion_state":"idle","grounded":true}`),
	}
	// Seed the remote process's local state without a WebSocket: this test
	// verifies the PostgreSQL request/reply transport, not socket writes.
	hubB.mu.Lock()
	hubB.instances[instanceID] = map[string]*presenceClient{remote.principal.SessionID: remote}
	hubB.avatarStates[instanceID] = map[string]PresenceEvent{remote.principal.SessionID: avatar}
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
		presence, hasPresence := hubA.presenceEvents[instanceID][remote.principal.SessionID]
		receivedAvatar, hasAvatar := hubA.avatarStates[instanceID][remote.principal.SessionID]
		hubA.mu.Unlock()
		if hasPresence && hasAvatar {
			if presence.Type != "presence.joined" || presence.UserID != remote.principal.UserID {
				t.Fatalf("unexpected hydrated remote presence: %+v", presence)
			}
			if receivedAvatar.Sequence != avatar.Sequence || receivedAvatar.UserID != avatar.UserID {
				t.Fatalf("unexpected hydrated remote avatar: %+v", receivedAvatar)
			}
			break
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("requesting node did not hydrate remote presence and avatar snapshot")
		case err := <-errA:
			t.Fatalf("node A listener stopped: %v", err)
		case err := <-errB:
			t.Fatalf("node B listener stopped: %v", err)
		case <-ctx.Done():
			t.Fatalf("context ended before snapshot hydration: %v", ctx.Err())
		}
	}

	heartbeatAt := time.Now().UTC()
	if err := fanoutB.Publish(ctx, PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "presence.heartbeat",
		WorldInstanceID: instanceID, SessionID: remote.principal.SessionID,
		UserID: remote.principal.UserID, At: heartbeatAt,
	}); err != nil {
		t.Fatalf("publish remote heartbeat: %v", err)
	}
	for {
		hubA.mu.Lock()
		presence := hubA.presenceEvents[instanceID][remote.principal.SessionID]
		hubA.mu.Unlock()
		if presence.Type == "presence.joined" && presence.At.Equal(heartbeatAt) { break }
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("requesting node did not receive remote heartbeat")
		case err := <-errA:
			t.Fatalf("node A listener stopped: %v", err)
		case err := <-errB:
			t.Fatalf("node B listener stopped: %v", err)
		case <-ctx.Done():
			t.Fatalf("context ended before heartbeat delivery: %v", ctx.Err())
		}
	}

	hubA.expireRemotePresence(heartbeatAt.Add(remotePresenceLease + time.Second))
	hubA.mu.Lock()
	expiredPresence := hubA.presenceEvents[instanceID][remote.principal.SessionID]
	_, avatarStillPresent := hubA.avatarStates[instanceID][remote.principal.SessionID]
	hubA.mu.Unlock()
	if expiredPresence.Type != "presence.left" || avatarStillPresent {
		t.Fatalf("remote heartbeat lease did not expire member/avatar: presence=%+v avatar_present=%v", expiredPresence, avatarStillPresent)
	}
}
