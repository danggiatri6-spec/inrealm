package world

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/terrain"
	"github.com/gorilla/websocket"
)

type terrainIntegrationResolver struct{ userID string }

func (r terrainIntegrationResolver) Resolve(*http.Request) (identity.Principal, error) {
	return identity.Principal{UserID: r.userID}, nil
}

// This covers the real HTTP write path: authenticated PUT -> PostgreSQL terrain
// persistence -> per-instance event persistence -> PresenceHub publication.
func TestTerrainHTTPPutPersistsChunkAndRealtimeEvent(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	var ownerID string
	if err := db.QueryRowContext(ctx,
		"INSERT INTO users(email, display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("terrain-http-%s@example.test", suffix), "Terrain HTTP Integration").Scan(&ownerID); err != nil {
		t.Fatalf("create owner: %v", err)
	}

	worldStore := SQLStore{DB: db}
	w, err := worldStore.Create(ctx, ownerID, CreateInput{
		Slug: "terrain-http-" + time.Now().UTC().Format("20060102150405"),
		Name: "Terrain HTTP Integration",
		Type: TypeResident,
		Visibility: VisibilityPublic,
	})
	if err != nil {
		t.Fatalf("create world: %v", err)
	}
	active := StateActive
	if _, err := worldStore.Update(ctx, ownerID, w.ID, UpdateInput{State: &active}); err != nil {
		t.Fatalf("activate world: %v", err)
	}
	pkg, err := worldStore.PublishScenePackage(ctx, ownerID, w.ID, PublishScenePackageInput{
		SceneID: "terrain-http-test", Version: "1", Name: "Terrain HTTP Test",
		ManifestURL: "https://assets.example.test/terrain-http/manifest.json",
		ManifestSHA256: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
	})
	if err != nil {
		t.Fatalf("publish scene package: %v", err)
	}
	entry, err := worldStore.EnterWorld(ctx, ownerID, w.ID, EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "terrain-http", ProtocolVersion: runtimeProtocolVersion,
	})
	if err != nil {
		t.Fatalf("enter world: %v", err)
	}

	hub := NewPresenceHub()
	mux := http.NewServeMux()
	auth := identity.Authenticator{Resolver: terrainIntegrationResolver{userID: ownerID}}
	terrain.Handler{
		Store: terrain.SQLStore{DB: db},
		Replicator: TerrainReplication{DB: db, Hub: hub},
	}.Register(mux, auth)
	RuntimeHandler{Store: worldStore, Hub: hub}.Register(mux, auth)
	server := httptest.NewServer(mux)
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") +
		"/api/v1/instances/" + entry.WorldInstanceID + "/realtime"
	header := http.Header{"Authorization": []string{"Bearer " + entry.WSTicket}}
	conn, response, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		if response != nil { t.Fatalf("dial runtime websocket: %v (status %s)", err, response.Status) }
		t.Fatalf("dial runtime websocket: %v", err)
	}
	defer conn.Close()

	body := `{"expected_version":0,"samples_per_side":2,"chunk_world_size":10,"sample_spacing":10,"elevations":[-12,-12,-8,-8]}`
	req, err := http.NewRequest(http.MethodPut,
		server.URL+"/api/v1/worlds/"+w.ID+"/terrain/chunks/-3/4", strings.NewReader(body))
	if err != nil { t.Fatalf("create terrain PUT request: %v", err) }
	response, err = server.Client().Do(req)
	if err != nil { t.Fatalf("send terrain PUT: %v", err) }
	responseBody, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("terrain PUT status = %d, want 200: %s", response.StatusCode, responseBody)
	}

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var receivedTerrainEvent bool
	for !receivedTerrainEvent {
		var event PresenceEvent
		if err := conn.ReadJSON(&event); err != nil {
			t.Fatalf("read terrain update websocket event: %v", err)
		}
		if event.Type != "terrain.chunk.updated" { continue }
		if event.WorldInstanceID != entry.WorldInstanceID || event.Sequence <= 0 {
			t.Fatalf("unexpected terrain event envelope: %+v", event)
		}
		var payload terrainChunkUpdatedPayload
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatalf("decode websocket terrain payload: %v", err)
		}
		if payload.WorldID != w.ID || payload.ChunkX != -3 || payload.ChunkY != 4 ||
			payload.TerrainVersion != 1 || !payload.FetchRequired {
			t.Fatalf("unexpected websocket terrain payload: %+v", payload)
		}
		receivedTerrainEvent = true
	}

	var terrainVersion uint64
	if err := db.QueryRowContext(ctx, `SELECT version FROM world_terrain_chunks
		WHERE world_id=$1 AND chunk_x=-3 AND chunk_y=4`, w.ID).Scan(&terrainVersion); err != nil {
		t.Fatalf("read persisted terrain chunk: %v", err)
	}
	if terrainVersion != 1 {
		t.Fatalf("terrain version = %d, want 1", terrainVersion)
	}

	var eventCount int
	var payload string
	if err := db.QueryRowContext(ctx, `SELECT count(*), (array_agg(payload::text))[1]
		FROM world_instance_events
		WHERE instance_id=$1 AND event_type='terrain.chunk.updated'`, entry.WorldInstanceID).Scan(&eventCount, &payload); err != nil {
		t.Fatalf("read persisted terrain event: %v", err)
	}
	if eventCount != 1 {
		t.Fatalf("terrain event count = %d, want 1; payload=%s", eventCount, payload)
	}
	var event struct {
		ChunkX int32 `json:"chunk_x"`
		ChunkY int32 `json:"chunk_y"`
		TerrainVersion uint64 `json:"terrain_version"`
		FetchRequired bool `json:"fetch_required"`
	}
	if err := json.Unmarshal([]byte(payload), &event); err != nil {
		t.Fatalf("decode terrain invalidation payload: %v; payload=%s", err, payload)
	}
	if event.ChunkX != -3 || event.ChunkY != 4 || event.TerrainVersion != 1 || !event.FetchRequired {
		t.Fatalf("unexpected terrain invalidation payload: %+v", event)
	}
}
