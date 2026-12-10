package world

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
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

	// Enter a second session ticket for the same instance so two independent
	// InRealm processes can each hold a local WebSocket for this instance.
	entryB, err := worldStore.EnterWorld(ctx, ownerID, w.ID, EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "terrain-http", ProtocolVersion: runtimeProtocolVersion,
	})
	if err != nil { t.Fatalf("enter second runtime session: %v", err) }

	hubA, hubB := NewPresenceHub(), NewPresenceHub()
	hubA.EnableDurableEventDispatch()
	hubB.EnableDurableEventDispatch()
	auth := identity.Authenticator{Resolver: terrainIntegrationResolver{userID: ownerID}}

	terrainReplication := TerrainReplication{DB: db, Hub: hubA}
	muxA := http.NewServeMux()
	terrain.Handler{
		Store: terrain.SQLStore{DB: db, LayerEvents: terrainReplication},
		Replicator: terrainReplication,
	}.Register(muxA, auth)
	RuntimeHandler{Store: worldStore, Hub: hubA}.Register(muxA, auth)
	serverA := httptest.NewServer(muxA)
	defer serverA.Close()

	muxB := http.NewServeMux()
	RuntimeHandler{Store: worldStore, Hub: hubB}.Register(muxB, auth)
	serverB := httptest.NewServer(muxB)
	defer serverB.Close()

	dispatcherCtxA, cancelDispatcherA := context.WithCancel(ctx)
	defer cancelDispatcherA()
	dispatcherCtxB, cancelDispatcherB := context.WithCancel(ctx)
	defer cancelDispatcherB()
	dispatcherA := RuntimeEventDispatcher{DB: db, Hub: hubA, NodeID: "terrain-integration-node-a"}
	dispatcherB := RuntimeEventDispatcher{DB: db, Hub: hubB, NodeID: "terrain-integration-node-b"}
	go func() { _ = dispatcherA.Run(dispatcherCtxA) }()
	go func() { _ = dispatcherB.Run(dispatcherCtxB) }()

	// Wait until both independent cursors have been seeded before creating events.
	cursorDeadline := time.Now().Add(5 * time.Second)
	for {
		var cursorCount int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM world_runtime_dispatch_cursors
			WHERE instance_id=$1 AND node_id IN ('terrain-integration-node-a','terrain-integration-node-b')`,
			entry.WorldInstanceID).Scan(&cursorCount); err != nil {
			t.Fatalf("check dispatcher cursor initialization: %v", err)
		}
		if cursorCount == 2 { break }
		if time.Now().After(cursorDeadline) { t.Fatal("timed out waiting for both dispatcher cursors") }
		time.Sleep(10 * time.Millisecond)
	}

	dial := func(serverURL, ticket string) *websocket.Conn {
		t.Helper()
		wsURL := "ws" + strings.TrimPrefix(serverURL, "http") +
			"/api/v1/instances/" + entry.WorldInstanceID + "/realtime"
		header := http.Header{"Authorization": []string{"Bearer " + ticket}}
		conn, response, err := websocket.DefaultDialer.Dial(wsURL, header)
		if err != nil {
			if response != nil { t.Fatalf("dial runtime websocket: %v (status %s)", err, response.Status) }
			t.Fatalf("dial runtime websocket: %v", err)
		}
		return conn
	}
	connA := dial(serverA.URL, entry.WSTicket)
	defer connA.Close()
	connB := dial(serverB.URL, entryB.WSTicket)
	defer connB.Close()
	_ = connA.SetReadDeadline(time.Now().Add(5 * time.Second))
	_ = connB.SetReadDeadline(time.Now().Add(5 * time.Second))
	var joinA, joinB PresenceEvent
	if err := connA.ReadJSON(&joinA); err != nil || joinA.Type != "presence.joined" {
		t.Fatalf("read node A join event: %+v, err=%v", joinA, err)
	}
	if err := connB.ReadJSON(&joinB); err != nil || joinB.Type != "presence.joined" {
		t.Fatalf("read node B join event: %+v, err=%v", joinB, err)
	}

	body := `{"expected_version":0,"samples_per_side":2,"chunk_world_size":10,"sample_spacing":10,"elevations":[-12,-12,-8,-8]}`
	req, err := http.NewRequest(http.MethodPut,
		serverA.URL+"/api/v1/worlds/"+w.ID+"/terrain/chunks/-3/4", strings.NewReader(body))
	if err != nil { t.Fatalf("create terrain PUT request: %v", err) }
	response, err := serverA.Client().Do(req)
	if err != nil { t.Fatalf("send terrain PUT: %v", err) }
	responseBody, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("terrain PUT status = %d, want 200: %s", response.StatusCode, responseBody)
	}

	for nodeName, conn := range map[string]*websocket.Conn{"node-a": connA, "node-b": connB} {
		var receivedTerrainEvent bool
		for !receivedTerrainEvent {
			var event PresenceEvent
			if err := conn.ReadJSON(&event); err != nil {
				t.Fatalf("%s did not receive terrain update from durable dispatcher: %v", nodeName, err)
			}
			if event.Type != "terrain.chunk.updated" { continue }
			if event.WorldInstanceID != entry.WorldInstanceID || event.Sequence <= 0 {
				t.Fatalf("%s received unexpected terrain event envelope: %+v", nodeName, event)
			}
			var payload terrainChunkUpdatedPayload
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				t.Fatalf("%s decode websocket terrain payload: %v", nodeName, err)
			}
			if payload.WorldID != w.ID || payload.ChunkX != -3 || payload.ChunkY != 4 ||
				payload.TerrainVersion != 1 || !payload.FetchRequired {
				t.Fatalf("%s received unexpected terrain payload: %+v", nodeName, payload)
			}
			receivedTerrainEvent = true
		}
	}

	var terrainVersion uint64
	if err := db.QueryRowContext(ctx, `SELECT version FROM world_terrain_chunks
		WHERE world_id=$1 AND chunk_x=-3 AND chunk_y=4`, w.ID).Scan(&terrainVersion); err != nil {
		t.Fatalf("read persisted terrain chunk: %v", err)
	}
	if terrainVersion != 1 {
		t.Fatalf("terrain version = %d, want 1", terrainVersion)
	}

	// Legacy Terrain HTTP writes must be mirrored transactionally into the
	// new default-layer representation until layer-aware endpoints are enabled.
	var mirroredCount int
	var mirroredHeightOffsetsJSON string
	if err := db.QueryRowContext(ctx, `
		SELECT count(*), (array_agg(c.height_offsets::text))[1]
		FROM world_terrain_layer_chunks c
		JOIN world_terrain_layers l ON l.world_id = c.world_id AND l.id = c.layer_id
		WHERE c.world_id = $1 AND c.chunk_x = -3 AND c.chunk_y = 4
		  AND l.reference_elevation_m = 0
	`, w.ID).Scan(&mirroredCount, &mirroredHeightOffsetsJSON); err != nil {
		t.Fatalf("read default-layer terrain mirror: %v", err)
	}
	var mirroredHeightOffsets []float64
	if err := json.Unmarshal([]byte(mirroredHeightOffsetsJSON), &mirroredHeightOffsets); err != nil {
		t.Fatalf("decode default-layer terrain mirror: %v; offsets=%s", err, mirroredHeightOffsetsJSON)
	}
	wantOffsets := []float64{-12, -12, -8, -8}
	offsetsMatch := len(mirroredHeightOffsets) == len(wantOffsets)
	if offsetsMatch {
		for i := range wantOffsets {
			if math.Abs(mirroredHeightOffsets[i]-wantOffsets[i]) > 1e-9 {
				offsetsMatch = false
				break
			}
		}
	}
	if mirroredCount != 1 || !offsetsMatch {
		t.Fatalf("legacy terrain was not mirrored into the default layer: count=%d offsets=%v raw=%s", mirroredCount, mirroredHeightOffsets, mirroredHeightOffsetsJSON)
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

	// Exercise the layer-aware HTTP resources against the same running runtime.
	layerRequest, err := http.NewRequest(http.MethodPost,
		serverA.URL+"/api/v1/worlds/"+w.ID+"/terrain/layers",
		strings.NewReader(`{"name":"Upper","reference_elevation_m":200,"min_height_offset_m":-30,"max_height_offset_m":80}`))
	if err != nil { t.Fatalf("create layer request: %v",err) }
	layerResponse, err := serverA.Client().Do(layerRequest)
	if err != nil { t.Fatalf("create layer request: %v",err) }
	layerBody, _ := io.ReadAll(layerResponse.Body); _ = layerResponse.Body.Close()
	if layerResponse.StatusCode != http.StatusCreated { t.Fatalf("create layer status=%d body=%s",layerResponse.StatusCode,layerBody) }
	var layer terrain.Layer
	if err:=json.Unmarshal(layerBody,&layer);err!=nil{t.Fatalf("decode created layer: %v",err)}

	chunkRequest,err:=http.NewRequest(http.MethodPut,
		serverA.URL+"/api/v1/worlds/"+w.ID+"/terrain/layers/"+layer.ID+"/chunks/5/-2",
		strings.NewReader(`{"expected_version":0,"samples_per_side":2,"chunk_world_size":10,"sample_spacing":10,"height_offsets":[10,10,20,20]}`))
	if err!=nil{t.Fatalf("create layer chunk request: %v",err)}
	chunkResponse,err:=serverA.Client().Do(chunkRequest);if err!=nil{t.Fatalf("write layer chunk: %v",err)}
	chunkBody,_:=io.ReadAll(chunkResponse.Body);_ = chunkResponse.Body.Close()
	if chunkResponse.StatusCode!=http.StatusOK{t.Fatalf("layer chunk status=%d body=%s",chunkResponse.StatusCode,chunkBody)}
	chunkUpdateRequest,err:=http.NewRequest(http.MethodPut,
		serverA.URL+"/api/v1/worlds/"+w.ID+"/terrain/layers/"+layer.ID+"/chunks/5/-2",
		strings.NewReader(`{"expected_version":1,"samples_per_side":2,"chunk_world_size":10,"sample_spacing":10,"height_offsets":[15,15,25,25]}`))
	if err!=nil{t.Fatalf("create layer chunk update request: %v",err)}
	chunkUpdateResponse,err:=serverA.Client().Do(chunkUpdateRequest);if err!=nil{t.Fatalf("update layer chunk: %v",err)}
	chunkUpdateBody,_:=io.ReadAll(chunkUpdateResponse.Body);_ = chunkUpdateResponse.Body.Close()
	if chunkUpdateResponse.StatusCode!=http.StatusOK{t.Fatalf("layer chunk update status=%d body=%s",chunkUpdateResponse.StatusCode,chunkUpdateBody)}
	layerUpdateRequest,err:=http.NewRequest(http.MethodPatch,
		serverA.URL+"/api/v1/worlds/"+w.ID+"/terrain/layers/"+layer.ID,
		strings.NewReader(`{"expected_version":1,"name":"Upper Revised","reference_elevation_m":210,"min_height_offset_m":-40,"max_height_offset_m":90}`))
	if err!=nil{t.Fatalf("create layer update request: %v",err)}
	layerUpdateResponse,err:=serverA.Client().Do(layerUpdateRequest);if err!=nil{t.Fatalf("update terrain layer: %v",err)}
	layerUpdateBody,_:=io.ReadAll(layerUpdateResponse.Body);_ = layerUpdateResponse.Body.Close()
	if layerUpdateResponse.StatusCode!=http.StatusOK{t.Fatalf("layer update status=%d body=%s",layerUpdateResponse.StatusCode,layerUpdateBody)}

	waterRequest,err:=http.NewRequest(http.MethodPut,
		serverA.URL+"/api/v1/worlds/"+w.ID+"/terrain/layers/"+layer.ID+"/water",
		strings.NewReader(`{"expected_version":1,"surface_elevation_m":215}`))
	if err!=nil{t.Fatalf("create water config request: %v",err)}
	waterResponse,err:=serverA.Client().Do(waterRequest);if err!=nil{t.Fatalf("update water config: %v",err)}
	waterBody,_:=io.ReadAll(waterResponse.Body);_ = waterResponse.Body.Close()
	if waterResponse.StatusCode!=http.StatusOK{t.Fatalf("water config status=%d body=%s",waterResponse.StatusCode,waterBody)}
	waterUpdateRequest,err:=http.NewRequest(http.MethodPut,
		serverA.URL+"/api/v1/worlds/"+w.ID+"/terrain/layers/"+layer.ID+"/water",
		strings.NewReader(`{"expected_version":2,"surface_elevation_m":220}`))
	if err!=nil{t.Fatalf("create water config update request: %v",err)}
	waterUpdateResponse,err:=serverA.Client().Do(waterUpdateRequest);if err!=nil{t.Fatalf("update water config again: %v",err)}
	waterUpdateBody,_:=io.ReadAll(waterUpdateResponse.Body);_ = waterUpdateResponse.Body.Close()
	if waterUpdateResponse.StatusCode!=http.StatusOK{t.Fatalf("water config second update status=%d body=%s",waterUpdateResponse.StatusCode,waterUpdateBody)}

	bodyRequest,err:=http.NewRequest(http.MethodPost,
		serverA.URL+"/api/v1/worlds/"+w.ID+"/terrain/layers/"+layer.ID+"/water-bodies",
		strings.NewReader(`{"water_type":"river","name":"Creek","geometry":{"type":"LineString","coordinates":[[0,0],[10,5]]}}`))
	if err!=nil{t.Fatalf("create water body request: %v",err)}
	bodyResponse,err:=serverA.Client().Do(bodyRequest);if err!=nil{t.Fatalf("create water body: %v",err)}
	bodyResponseBody,_:=io.ReadAll(bodyResponse.Body);_ = bodyResponse.Body.Close()
	if bodyResponse.StatusCode!=http.StatusCreated{t.Fatalf("water body status=%d body=%s",bodyResponse.StatusCode,bodyResponseBody)}
	var createdBody terrain.WaterBody
	if err:=json.Unmarshal(bodyResponseBody,&createdBody);err!=nil{t.Fatalf("decode created water body: %v",err)}
	bodyUpdateRequest,err:=http.NewRequest(http.MethodPatch,
		serverA.URL+"/api/v1/worlds/"+w.ID+"/terrain/layers/"+layer.ID+"/water-bodies/"+createdBody.ID,
		strings.NewReader(`{"expected_version":1,"water_type":"river","name":"Updated creek","geometry":{"type":"LineString","coordinates":[[0,0],[15,8]]}}`))
	if err!=nil{t.Fatalf("create water body update request: %v",err)}
	bodyUpdateResponse,err:=serverA.Client().Do(bodyUpdateRequest);if err!=nil{t.Fatalf("update water body: %v",err)}
	bodyUpdateBody,_:=io.ReadAll(bodyUpdateResponse.Body);_ = bodyUpdateResponse.Body.Close()
	if bodyUpdateResponse.StatusCode!=http.StatusOK{t.Fatalf("water body update status=%d body=%s",bodyUpdateResponse.StatusCode,bodyUpdateBody)}
	bodyDeleteRequest,err:=http.NewRequest(http.MethodDelete,
		serverA.URL+"/api/v1/worlds/"+w.ID+"/terrain/layers/"+layer.ID+"/water-bodies/"+createdBody.ID,
		strings.NewReader(`{"expected_version":2}`))
	if err!=nil{t.Fatalf("create water body delete request: %v",err)}
	bodyDeleteResponse,err:=serverA.Client().Do(bodyDeleteRequest);if err!=nil{t.Fatalf("delete water body: %v",err)}
	bodyDeleteBody,_:=io.ReadAll(bodyDeleteResponse.Body);_ = bodyDeleteResponse.Body.Close()
	if bodyDeleteResponse.StatusCode!=http.StatusOK{t.Fatalf("water body delete status=%d body=%s",bodyDeleteResponse.StatusCode,bodyDeleteBody)}

	expectedEvents:=map[string]int{
		"terrain.layer.created":1,
		"terrain.layer.updated":1,
		"terrain.layer.chunk.updated":3,
		"terrain.layer.water.updated":2,
		"terrain.layer.water_body.created":1,
		"terrain.layer.water_body.updated":1,
		"terrain.layer.water_body.deleted":1,
	}
	for eventType,want:=range expectedEvents{
		var count int
		if err:=db.QueryRowContext(ctx,`SELECT count(*) FROM world_instance_events WHERE instance_id=$1 AND event_type=$2`,entry.WorldInstanceID,eventType).Scan(&count);err!=nil{
			t.Fatalf("count %s events: %v",eventType,err)
		}
		if count!=want{t.Fatalf("event %s count=%d, want %d",eventType,count,want)}
	}
}


// A tenant that knows another private world's UUID and chunk coordinates must
// still be unable to read or overwrite its terrain through the real HTTP API.
func TestTerrainHTTPRejectsCrossTenantPrivateWorldAccess(t *testing.T) {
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
	createUser := func(email, displayName string) string {
		t.Helper()
		var userID string
		if err := db.QueryRowContext(ctx,
			"INSERT INTO users(email, display_name) VALUES($1,$2) RETURNING id::text",
			email+"-"+suffix+"@example.test", displayName).Scan(&userID); err != nil {
			t.Fatalf("create user %s: %v", displayName, err)
		}
		return userID
	}
	ownerID := createUser("terrain-owner", "Private Terrain Owner")
	attackerID := createUser("terrain-attacker", "Unrelated Tenant")

	worldStore := SQLStore{DB: db}
	privateWorld, err := worldStore.Create(ctx, ownerID, CreateInput{
		Slug: "private-terrain-" + strings.ReplaceAll(suffix, ".", "-"),
		Name: "Private Tenant Terrain",
		Type: TypeResident,
		Visibility: VisibilityPrivate,
	})
	if err != nil {
		t.Fatalf("create private world: %v", err)
	}

	terrainStore := terrain.SQLStore{DB: db}
	original, err := terrainStore.PutChunk(ctx, ownerID, privateWorld.ID, 7, -4, terrain.PutChunkInput{
		ExpectedVersion: 0,
		SamplesPerSide: 2,
		ChunkWorldSize: 10,
		SampleSpacing: 10,
		Elevations: []float64{-30, -30, -25, -25},
	})
	if err != nil {
		t.Fatalf("seed private terrain chunk: %v", err)
	}

	mux := http.NewServeMux()
	terrain.Handler{Store: terrainStore}.Register(mux,
		identity.Authenticator{Resolver: terrainIntegrationResolver{userID: attackerID}})
	server := httptest.NewServer(mux)
	defer server.Close()

	getRequest, err := http.NewRequestWithContext(ctx, http.MethodGet,
		server.URL+"/api/v1/worlds/"+privateWorld.ID+"/terrain/chunks/7/-4", nil)
	if err != nil {
		t.Fatalf("create cross-tenant GET request: %v", err)
	}
	getResponse, err := server.Client().Do(getRequest)
	if err != nil {
		t.Fatalf("send cross-tenant GET request: %v", err)
	}
	_, _ = io.Copy(io.Discard, getResponse.Body)
	_ = getResponse.Body.Close()
	if getResponse.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant terrain GET status = %d, want 404", getResponse.StatusCode)
	}

	putBody := `{"expected_version":1,"samples_per_side":2,"chunk_world_size":10,"sample_spacing":10,"elevations":[100,100,100,100]}`
	putRequest, err := http.NewRequestWithContext(ctx, http.MethodPut,
		server.URL+"/api/v1/worlds/"+privateWorld.ID+"/terrain/chunks/7/-4",
		strings.NewReader(putBody))
	if err != nil {
		t.Fatalf("create cross-tenant PUT request: %v", err)
	}
	putResponse, err := server.Client().Do(putRequest)
	if err != nil {
		t.Fatalf("send cross-tenant PUT request: %v", err)
	}
	_, _ = io.Copy(io.Discard, putResponse.Body)
	_ = putResponse.Body.Close()
	if putResponse.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-tenant terrain PUT status = %d, want 403", putResponse.StatusCode)
	}

	unchanged, err := terrainStore.GetChunk(ctx, ownerID, privateWorld.ID, 7, -4)
	if err != nil {
		t.Fatalf("owner cannot read seeded terrain after rejected attack: %v", err)
	}
	if unchanged.Version != original.Version ||
		len(unchanged.Elevations) != len(original.Elevations) ||
		unchanged.Elevations[0] != -30 || unchanged.Elevations[2] != -25 {
		t.Fatalf("unauthorized PUT modified private terrain: before=%+v after=%+v", original, unchanged)
	}
}
