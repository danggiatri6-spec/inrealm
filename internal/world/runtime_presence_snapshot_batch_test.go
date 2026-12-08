package world

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestPresenceHubLocalSnapshotEventsAllBatched(t *testing.T) {
	hub := NewPresenceHub()
	now := time.Now().UTC()
	const (
		instanceCount = 2
		sessionsPerInstance = 200
		batchSize = 128
	)
	for instance := 0; instance < instanceCount; instance++ {
		instanceID := fmt.Sprintf("a1111111-1111-4111-8111-%012d", instance+1)
		hub.instances[instanceID] = make(map[string]*presenceClient, sessionsPerInstance)
		hub.avatarStates[instanceID] = make(map[string]PresenceEvent, sessionsPerInstance)
		for session := 0; session < sessionsPerInstance; session++ {
			sessionID := fmt.Sprintf("b2222222-2222-4222-8222-%012d", instance*sessionsPerInstance+session+1)
			userID := fmt.Sprintf("c3333333-3333-4333-8333-%012d", instance*sessionsPerInstance+session+1)
			principal := PresencePrincipal{WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID}
			hub.instances[instanceID][sessionID] = &presenceClient{principal: principal, joinedAt: now, lastSeenAt: now}
			hub.avatarStates[instanceID][sessionID] = PresenceEvent{
				ProtocolVersion: runtimeProtocolVersion, Type: "avatar.state",
				WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID,
				Sequence: 1, At: now, Payload: []byte(`{"position":[0,0,0]}`),
			}
		}
	}

	batches := 0
	totalEvents := 0
	byInstance := make(map[string]int)
	err := hub.localSnapshotEventsAllBatched(batchSize, func(events []PresenceEvent) error {
		batches++
		if len(events) > batchSize*2 {
			t.Fatalf("batch has %d events; maximum is %d", len(events), batchSize*2)
		}
		if len(events)%2 != 0 {
			t.Fatalf("expected presence/avatar event pairs, got %d events", len(events))
		}
		totalEvents += len(events)
		for _, event := range events {
			if event.Type != "presence.joined" && event.Type != "avatar.state" {
				t.Fatalf("unexpected snapshot event type %q", event.Type)
			}
			byInstance[event.WorldInstanceID]++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("publish snapshot batches: %v", err)
	}
	if batches != 4 {
		t.Fatalf("expected 4 batches, got %d", batches)
	}
	if totalEvents != instanceCount*sessionsPerInstance*2 {
		t.Fatalf("expected %d events, got %d", instanceCount*sessionsPerInstance*2, totalEvents)
	}
	for instance := 0; instance < instanceCount; instance++ {
		instanceID := fmt.Sprintf("a1111111-1111-4111-8111-%012d", instance+1)
		if got := byInstance[instanceID]; got != sessionsPerInstance*2 {
			t.Fatalf("instance %s: expected %d events, got %d", instanceID, sessionsPerInstance*2, got)
		}
	}
}

func TestPresenceHubLocalSnapshotEventsAllBatchedReturnsPublishError(t *testing.T) {
	hub := NewPresenceHub()
	want := errors.New("publish failed")
	err := hub.localSnapshotEventsAllBatched(8, func([]PresenceEvent) error { return want })
	if err != nil {
		t.Fatalf("empty snapshot should not invoke publisher: %v", err)
	}
	hub.instances["a1111111-1111-4111-8111-000000000001"] = map[string]*presenceClient{
		"b2222222-2222-4222-8222-000000000001": {
			principal: PresencePrincipal{
				WorldInstanceID: "a1111111-1111-4111-8111-000000000001",
				SessionID: "b2222222-2222-4222-8222-000000000001",
				UserID: "c3333333-3333-4333-8333-000000000001",
			},
		},
	}
	err = hub.localSnapshotEventsAllBatched(8, func([]PresenceEvent) error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("expected publish error %v, got %v", want, err)
	}
}
