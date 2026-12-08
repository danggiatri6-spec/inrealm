package world

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// This opt-in test exercises the real LISTEN disconnect/reconnect path and
// measures how long a peer takes to rebuild a high-cardinality presence/avatar
// view. It is intentionally excluded from ordinary CI runs.
func TestPostgresTransientFanoutHighCardinalityReconnect(t *testing.T) {
	if os.Getenv("INREALM_RUN_TRANSIENT_LOAD_TESTS") != "true" {
		t.Skip("set INREALM_RUN_TRANSIENT_LOAD_TESTS=true to run the PostgreSQL transient recovery load test")
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}

	sessionCount := 1000
	if raw := os.Getenv("INREALM_TRANSIENT_LOAD_SESSIONS"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 10000 {
			t.Fatalf("INREALM_TRANSIENT_LOAD_SESSIONS must be an integer from 1 to 10000, got %q", raw)
		}
		sessionCount = parsed
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	instanceID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	nodeSuffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	hubA, hubB := NewPresenceHub(), NewPresenceHub()
	readyA, readyB := make(chan struct{}), make(chan struct{})
	nodeA := "load-recovery-a-" + nodeSuffix
	nodeB := "load-recovery-b-" + nodeSuffix
	fanoutA := &PostgresRuntimeTransientFanout{DSN: dsn, Hub: hubA, NodeID: nodeA, Ready: readyA}
	fanoutB := &PostgresRuntimeTransientFanout{DSN: dsn, Hub: hubB, NodeID: nodeB, Ready: readyB}
	errA, errB := make(chan error, 1), make(chan error, 1)
	go func() { errA <- fanoutA.Run(ctx) }()
	go func() { errB <- fanoutB.Run(ctx) }()

	waitReady := func(label string, ready <-chan struct{}, runErr <-chan error) {
		t.Helper()
		select {
		case <-ready:
		case err := <-runErr:
			t.Fatalf("%s transient listener stopped before ready: %v", label, err)
		case <-ctx.Done():
			t.Fatalf("%s transient listener did not become ready: %v", label, ctx.Err())
		}
	}
	waitReady("node A", readyA, errA)
	waitReady("node B", readyB, errB)

	now := time.Now().UTC()
	members := make(map[string]*presenceClient, sessionCount)
	avatars := make(map[string]PresenceEvent, sessionCount)
	for i := 0; i < sessionCount; i++ {
		sessionID := fmt.Sprintf("bbbbbbbb-bbbb-4bbb-8bbb-%012d", i+1)
		userID := fmt.Sprintf("cccccccc-cccc-4ccc-8ccc-%012d", i+1)
		members[sessionID] = &presenceClient{
			principal: PresencePrincipal{WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID},
			joinedAt: now, lastSeenAt: now,
		}
		avatars[sessionID] = PresenceEvent{
			ProtocolVersion: runtimeProtocolVersion, Type: "avatar.state",
			WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID,
			Sequence: 1, At: now, Payload: []byte(`{"position":[1,2,3],"rotation":[0,0,0,1]}`),
		}
	}
	hubA.mu.Lock()
	hubA.instances[instanceID] = members
	hubA.avatarStates[instanceID] = avatars
	hubA.mu.Unlock()

	queueBefore, err := fanoutA.NotificationQueueUsage(ctx)
	if err != nil {
		t.Fatalf("read PostgreSQL notification queue before reconnect: %v", err)
	}

	adminConn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to PostgreSQL to terminate listener: %v", err)
	}
	defer adminConn.Close(context.Background())

	var listenerPID int
	if err := adminConn.QueryRow(ctx,
		"SELECT pid FROM pg_stat_activity WHERE application_name = $1 AND state = 'idle' ORDER BY backend_start DESC LIMIT 1",
		"inrealm-transient-"+nodeA).Scan(&listenerPID); err != nil {
		t.Fatalf("find node A LISTEN backend: %v", err)
	}

	recoveryStarted := time.Now()
	var terminated bool
	if err := adminConn.QueryRow(ctx, "SELECT pg_terminate_backend($1)", listenerPID).Scan(&terminated); err != nil {
		t.Fatalf("terminate node A LISTEN backend: %v", err)
	}
	if !terminated {
		t.Fatal("PostgreSQL did not terminate node A LISTEN backend")
	}

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(110 * time.Second)
	defer deadline.Stop()
	for {
		hubB.mu.Lock()
		restored := 0
		for sessionID, member := range members {
			presence, hasPresence := hubB.presenceEvents[instanceID][sessionID]
			avatar, hasAvatar := hubB.avatarStates[instanceID][sessionID]
			if hasPresence && hasAvatar &&
				presence.Type == "presence.joined" &&
				presence.UserID == member.principal.UserID &&
				avatar.Type == "avatar.state" &&
				avatar.Sequence == avatars[sessionID].Sequence &&
				avatar.UserID == member.principal.UserID {
				restored++
			}
		}
		hubB.mu.Unlock()

		if restored == sessionCount {
			elapsed := time.Since(recoveryStarted)
			queueAfter, queueErr := fanoutA.NotificationQueueUsage(ctx)
			if queueErr != nil {
				t.Fatalf("read PostgreSQL notification queue after reconnect: %v", queueErr)
			}
			t.Logf("transient reconnect recovery: sessions=%d restored=%d elapsed=%s queue_usage_before=%.6f queue_usage_after=%.6f",
				sessionCount, restored, elapsed, queueBefore, queueAfter)
			return
		}

		select {
		case <-ticker.C:
		case err := <-errA:
			t.Fatalf("node A transient listener stopped: %v", err)
		case err := <-errB:
			t.Fatalf("node B transient listener stopped: %v", err)
		case <-deadline.C:
			t.Fatalf("recovery timeout: restored %d/%d sessions", restored, sessionCount)
		case <-ctx.Done():
			t.Fatalf("context ended during recovery: %v", ctx.Err())
		}
	}
}
