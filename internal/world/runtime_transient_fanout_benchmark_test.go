package world

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

func BenchmarkPostgresTransientFanoutSnapshotRecovery(b *testing.B) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		b.Skip("DATABASE_URL is not set; skipping PostgreSQL transient recovery benchmark")
	}

	for _, sessionCount := range []int{1000, 5000} {
		b.Run(fmt.Sprintf("sessions_%d", sessionCount), func(b *testing.B) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()

			hubA, hubB := NewPresenceHub(), NewPresenceHub()
			readyA, readyB := make(chan struct{}), make(chan struct{})
			fanoutA := &PostgresRuntimeTransientFanout{DSN: dsn, Hub: hubA, NodeID: fmt.Sprintf("bench-a-%d", sessionCount), Ready: readyA}
			fanoutB := &PostgresRuntimeTransientFanout{DSN: dsn, Hub: hubB, NodeID: fmt.Sprintf("bench-b-%d", sessionCount), Ready: readyB}
			errA, errB := make(chan error, 1), make(chan error, 1)
			go func() { errA <- fanoutA.Run(ctx) }()
			go func() { errB <- fanoutB.Run(ctx) }()
			waitReady := func(name string, ready <-chan struct{}, runErr <-chan error) {
				b.Helper()
				select {
				case <-ready:
				case err := <-runErr:
					b.Fatalf("%s listener failed: %v", name, err)
				case <-ctx.Done():
					b.Fatalf("%s listener did not become ready: %v", name, ctx.Err())
				}
			}
			waitReady("node A", readyA, errA)
			waitReady("node B", readyB, errB)
			b.Cleanup(func() {
				cancel()
				select {
				case <-errA:
				case <-time.After(3 * time.Second):
					b.Errorf("node A listener did not stop")
				}
				select {
				case <-errB:
				case <-time.After(3 * time.Second):
					b.Errorf("node B listener did not stop")
				}
			})

			instanceID := "a1111111-1111-4111-8111-000000000001"
			now := time.Now().UTC()
			members := make(map[string]*presenceClient, sessionCount)
			avatars := make(map[string]PresenceEvent, sessionCount)
			for i := 0; i < sessionCount; i++ {
				sessionID := fmt.Sprintf("b2222222-2222-4222-8222-%012d", i+1)
				userID := fmt.Sprintf("c3333333-3333-4333-8333-%012d", i+1)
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

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				hubB.mu.Lock()
				delete(hubB.presenceEvents, instanceID)
				delete(hubB.avatarStates, instanceID)
				hubB.mu.Unlock()
				b.StartTimer()

				started := time.Now()
				if err := fanoutA.publishLocalSnapshot(ctx); err != nil {
					b.Fatalf("publish %d-session recovery snapshot: %v", sessionCount, err)
				}
				deadline := time.NewTimer(2 * time.Minute)
				ticker := time.NewTicker(5 * time.Millisecond)
				recovered := false
				for !recovered {
					hubB.mu.Lock()
					presenceCount := len(hubB.presenceEvents[instanceID])
					avatarCount := len(hubB.avatarStates[instanceID])
					recovered = presenceCount == sessionCount && avatarCount == sessionCount
					if recovered {
						for sessionID, member := range members {
							presence, hasPresence := hubB.presenceEvents[instanceID][sessionID]
							avatar, hasAvatar := hubB.avatarStates[instanceID][sessionID]
							if !hasPresence || !hasAvatar || presence.UserID != member.principal.UserID ||
								presence.Type != "presence.joined" || avatar.UserID != member.principal.UserID || avatar.Sequence != 1 {
								recovered = false
								break
							}
						}
					}
					hubB.mu.Unlock()
					if recovered {
						break
					}
					select {
					case <-ticker.C:
					case err := <-errB:
						ticker.Stop()
						deadline.Stop()
						b.Fatalf("node B listener stopped during recovery: %v", err)
					case <-deadline.C:
						ticker.Stop()
						b.Fatalf("timed out recovering %d sessions: presence=%d avatar=%d", sessionCount, presenceCount, avatarCount)
					case <-ctx.Done():
						ticker.Stop()
						deadline.Stop()
						b.Fatalf("benchmark context ended during recovery: %v", ctx.Err())
					}
				}
				ticker.Stop()
				if !deadline.Stop() {
					select { case <-deadline.C: default: }
				}
				b.ReportMetric(float64(time.Since(started).Microseconds()), "recovery-us/op")
				if queueUsage, err := fanoutA.NotificationQueueUsage(ctx); err == nil {
					b.ReportMetric(queueUsage, "notify-queue-fraction")
				} else {
					b.Fatalf("read PostgreSQL notification queue usage: %v", err)
				}
			}
		})
	}
}
