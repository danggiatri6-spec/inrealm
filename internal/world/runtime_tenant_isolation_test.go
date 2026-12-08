package world

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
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

// Private tenant worlds must remain undiscoverable and unenterable by an
// unrelated account even if that account knows the world's UUID.
func TestPrivateTenantWorldIsNotDiscoverableOrEnterableByOtherUser(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	createUser := func(label string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
			fmt.Sprintf("tenant-isolation-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}
	ownerID, outsiderID := createUser("owner"), createUser("outsider")
	store := SQLStore{DB: db}
	tenantWorld, err := store.Create(ctx, ownerID, CreateInput{
		Slug: "tenant-private-" + time.Now().UTC().Format("20060102150405"),
		Name: "Private Tenant World", Type: TypeResident, Visibility: VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create private tenant world: %v", err) }

	if _, err := store.Get(ctx, outsiderID, tenantWorld.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unrelated user must not read private tenant world by UUID: %v", err)
	}
	worlds, err := store.List(ctx, outsiderID)
	if err != nil { t.Fatalf("list outsider worlds: %v", err) }
	for _, item := range worlds {
		if item.ID == tenantWorld.ID {
			t.Fatal("private tenant world leaked into unrelated user's world catalog")
		}
	}
	if _, err := store.EnterWorld(ctx, outsiderID, tenantWorld.ID, EnterWorldInput{
		ScenePackageID: "33333333-3333-4333-8333-333333333333",
		RoomKey: "private",
		ProtocolVersion: runtimeProtocolVersion,
	}); !errors.Is(err, ErrRuntimeAccess) {
		t.Fatalf("unrelated user must not enter private tenant world: %v", err)
	}
}
