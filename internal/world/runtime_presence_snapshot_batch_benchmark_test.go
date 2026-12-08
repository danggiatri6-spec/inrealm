package world

import (
	"fmt"
	"testing"
	"time"
)

var benchmarkSnapshotEventCount int

func BenchmarkPresenceHubLocalSnapshotEventsAllBatched(b *testing.B) {
	for _, sessionCount := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("sessions_%d", sessionCount), func(b *testing.B) {
			hub := NewPresenceHub()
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
					Sequence: 1, At: now, Payload: []byte(`{"position":[0,0,0]}`),
				}
			}
			hub.instances[instanceID] = members
			hub.avatarStates[instanceID] = avatars

			b.ReportAllocs()
			b.SetBytes(int64(sessionCount))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				eventCount := 0
				err := hub.localSnapshotEventsAllBatched(runtimeTransientSnapshotBatchSize, func(events []PresenceEvent) error {
					eventCount += len(events)
					return nil
				})
				if err != nil {
					b.Fatal(err)
				}
				benchmarkSnapshotEventCount = eventCount
			}
		})
	}
}
