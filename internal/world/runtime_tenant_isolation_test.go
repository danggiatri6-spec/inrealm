package world

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// A shared SL parcel is only an entry/identity boundary. InRealm realtime
// membership is scoped to a WorldInstanceID: tenants in different instances
// must not receive each other's presence, avatar or scene events.
func TestRuntimePresenceAndSceneEventsAreIsolatedAcrossTenantInstances(t *testing.T) {
	const (
		instanceA = "11111111-1111-4111-8111-111111111111"
		instanceB = "22222222-2222-4222-8222-222222222222"
	)
	store := &testTicketStore{tickets: map[string]PresencePrincipal{
		"ticket-a": {WorldInstanceID: instanceA, SessionID: "session-a", UserID: "tenant-a-user"},
		"ticket-b": {WorldInstanceID: instanceB, SessionID: "session-b", UserID: "tenant-b-user"},
		"ticket-a-wrong-instance": {WorldInstanceID: instanceA, SessionID: "session-a2", UserID: "tenant-a-user"},
	}}
	hub := NewPresenceHub()
	handler := RuntimeHandler{Store: store, Hub: hub}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances/{instanceID}/realtime", handler.realtime)
	server := httptest.NewServer(mux)
	defer server.Close()

	dial := func(instanceID, ticket string) (*websocket.Conn, *http.Response, error) {
		header := http.Header{"Authorization": []string{"Bearer " + ticket}}
		url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/instances/" + instanceID + "/realtime"
		return websocket.DefaultDialer.Dial(url, header)
	}

	// A ticket minted for tenant A cannot be replayed against tenant B's
	// instance endpoint, even if the caller knows the instance UUID.
	wrongConn, wrongResp, err := dial(instanceB, "ticket-a-wrong-instance")
	if err == nil {
		_ = wrongConn.Close()
		t.Fatal("ticket bound to tenant A instance was accepted for tenant B instance")
	}
	if wrongResp == nil || wrongResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong-instance ticket should return HTTP 401, response=%v error=%v", wrongResp, err)
	}

	a, _, err := dial(instanceA, "ticket-a")
	if err != nil { t.Fatalf("connect tenant A: %v", err) }
	defer a.Close()
	if event := readPresence(t, a); event.Type != "presence.joined" || event.UserID != "tenant-a-user" {
		t.Fatalf("unexpected tenant A initial presence: %+v", event)
	}

	b, _, err := dial(instanceB, "ticket-b")
	if err != nil { t.Fatalf("connect tenant B: %v", err) }
	defer b.Close()
	if event := readPresence(t, b); event.Type != "presence.joined" || event.UserID != "tenant-b-user" {
		t.Fatalf("tenant B received unexpected initial presence: %+v", event)
	}

	// A private scene mutation is broadcast only inside the originating
	// instance. It must never be visible to another tenant on the same SL land.
	hub.publish(PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion,
		Type: "entity.updated",
		WorldInstanceID: instanceA,
		SessionID: "session-a",
		UserID: "tenant-a-user",
		Sequence: 1,
		EntityID: "tenant-a-private-object",
		Payload: []byte(`{"private":true}`),
		At: time.Now().UTC(),
	})
	event := readPresence(t, a)
	if event.Type != "entity.updated" || event.EntityID != "tenant-a-private-object" {
		t.Fatalf("tenant A did not receive its own scene event: %+v", event)
	}

	_ = b.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	var leaked PresenceEvent
	if err := b.ReadJSON(&leaked); err == nil {
		t.Fatalf("tenant B received tenant A's private scene event: %+v", leaked)
	} else if timeout, ok := err.(net.Error); !ok || !timeout.Timeout() {
		t.Fatalf("expected a read timeout proving no cross-tenant event, got %v", err)
	}
	_ = b.SetReadDeadline(time.Time{})
}
