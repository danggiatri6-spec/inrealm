package world

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)


func TestSQLRuntimeEventDispatcherDoesNotStarveQuietInstance(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	var userID string
	if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("dispatcher-fairness-%s@example.test", suffix), "Dispatcher Fairness").Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	store := SQLStore{DB: db}
	w, err := store.Create(ctx, userID, CreateInput{
		Slug: "dispatcher-fairness-" + time.Now().UTC().Format("20060102150405"),
		Name: "Dispatcher Fairness", Type: TypeResident, Visibility: VisibilityPublic,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, userID, w.ID, UpdateInput{State: &active}); err != nil { t.Fatalf("activate world: %v", err) }
	pkg, err := store.PublishScenePackage(ctx, userID, w.ID, PublishScenePackageInput{
		SceneID: "dispatcher-fairness", Version: "1", Name: "Dispatcher Fairness",
		ManifestURL: "https://assets.example.test/dispatcher/manifest.json",
		ManifestSHA256: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
	})
	if err != nil { t.Fatalf("publish scene package: %v", err) }
	enter := func(room string) EnterWorldResult {
		t.Helper()
		entry, enterErr := store.EnterWorld(ctx, userID, w.ID, EnterWorldInput{
			ScenePackageID: pkg.ID, RoomKey: room, ProtocolVersion: runtimeProtocolVersion,
		})
		if enterErr != nil { t.Fatalf("enter room %s: %v", room, enterErr) }
		return entry
	}
	hot, quiet := enter("hot"), enter("quiet")
	if hot.WorldInstanceID == quiet.WorldInstanceID { t.Fatal("different room keys must create independent instances") }

	const nodeID = "fairness-integration-node"
	for _, instanceID := range []string{hot.WorldInstanceID, quiet.WorldInstanceID} {
		if _, err := db.ExecContext(ctx, "INSERT INTO world_runtime_dispatch_cursors(node_id,instance_id,last_sequence) VALUES($1,$2,0)", nodeID, instanceID); err != nil {
			t.Fatalf("create dispatcher cursor for %s: %v", instanceID, err)
		}
	}
	if _, err := db.ExecContext(ctx, "UPDATE world_runtime_dispatch_cursors SET updated_at=now()-interval '2 minutes' WHERE node_id=$1 AND instance_id=$2", nodeID, hot.WorldInstanceID); err != nil {
		t.Fatalf("age hot cursor: %v", err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE world_runtime_dispatch_cursors SET updated_at=now()-interval '1 minute' WHERE node_id=$1 AND instance_id=$2", nodeID, quiet.WorldInstanceID); err != nil {
		t.Fatalf("age quiet cursor: %v", err)
	}

	for i := 0; i < 40; i++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil { t.Fatalf("begin hot event transaction: %v", err) }
		sequence, err := nextEntitySequence(ctx, tx, hot.WorldInstanceID)
		if err != nil { _ = tx.Rollback(); t.Fatalf("allocate hot event sequence: %v", err) }
		if _, err := tx.ExecContext(ctx, "INSERT INTO world_instance_events(instance_id,sequence,event_type,payload) VALUES($1,$2,'test.dispatcher.hot','{}'::jsonb)", hot.WorldInstanceID, sequence); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert hot event: %v", err)
		}
		if err := tx.Commit(); err != nil { t.Fatalf("commit hot event: %v", err) }
	}
	quietTx, err := db.BeginTx(ctx, nil)
	if err != nil { t.Fatalf("begin quiet event transaction: %v", err) }
	quietSequence, err := nextEntitySequence(ctx, quietTx, quiet.WorldInstanceID)
	if err != nil { _ = quietTx.Rollback(); t.Fatalf("allocate quiet event sequence: %v", err) }
	if _, err := quietTx.ExecContext(ctx, "INSERT INTO world_instance_events(instance_id,sequence,event_type,payload) VALUES($1,$2,'test.dispatcher.quiet','{}'::jsonb)", quiet.WorldInstanceID, quietSequence); err != nil {
		_ = quietTx.Rollback()
		t.Fatalf("insert quiet event: %v", err)
	}
	if err := quietTx.Commit(); err != nil { t.Fatalf("commit quiet event: %v", err) }

	dispatcher := RuntimeEventDispatcher{DB: db, Hub: NewPresenceHub(), NodeID: nodeID, BatchSize: 16}
	conn, err := db.Conn(ctx)
	if err != nil { t.Fatalf("acquire dispatcher test connection: %v", err) }
	defer conn.Close()
	if err := dispatcher.dispatchBatch(ctx, conn); err != nil { t.Fatalf("dispatch first hot batch: %v", err) }
	var quietAfterFirst int64
	if err := db.QueryRowContext(ctx, "SELECT last_sequence FROM world_runtime_dispatch_cursors WHERE node_id=$1 AND instance_id=$2", nodeID, quiet.WorldInstanceID).Scan(&quietAfterFirst); err != nil {
		t.Fatalf("read quiet cursor after first batch: %v", err)
	}
	if quietAfterFirst != 0 { t.Fatalf("quiet cursor advanced in deliberately hot-first batch: %d", quietAfterFirst) }
	var hotAfterFirst int64
	if err := db.QueryRowContext(ctx, "SELECT last_sequence FROM world_runtime_dispatch_cursors WHERE node_id=$1 AND instance_id=$2", nodeID, hot.WorldInstanceID).Scan(&hotAfterFirst); err != nil {
		t.Fatalf("read hot cursor after first batch: %v", err)
	}
	if hotAfterFirst != 16 { t.Fatalf("hot instance should be capped at 16 events per batch: cursor=%d want=16", hotAfterFirst) }

	if err := dispatcher.dispatchBatch(ctx, conn); err != nil { t.Fatalf("dispatch second fair batch: %v", err) }
	var quietAfterSecond int64
	if err := db.QueryRowContext(ctx, "SELECT last_sequence FROM world_runtime_dispatch_cursors WHERE node_id=$1 AND instance_id=$2", nodeID, quiet.WorldInstanceID).Scan(&quietAfterSecond); err != nil {
		t.Fatalf("read quiet cursor after second batch: %v", err)
	}
	if quietAfterSecond != quietSequence { t.Fatalf("quiet instance was starved by hot backlog: cursor=%d want=%d", quietAfterSecond, quietSequence) }
}

func TestSQLStoreTwoUsersEnterSameWorldInstance(t *testing.T) {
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
		if err := db.QueryRowContext(ctx, "INSERT INTO users(email, display_name) VALUES($1,$2) RETURNING id::text",
			fmt.Sprintf("%s-%s@example.test", label, suffix), label).Scan(&id); err != nil { t.Fatalf("create user: %v", err) }
		return id
	}
	ownerID, visitorID := createUser("runtime-owner"), createUser("runtime-visitor")
	store := SQLStore{DB:db}
	w, err := store.Create(ctx, ownerID, CreateInput{
		Slug:"runtime-"+time.Now().UTC().Format("20060102150405"),
		Name:"Runtime Verification", Type:TypeResident, Visibility:VisibilityPublic,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, ownerID, w.ID, UpdateInput{State:&active}); err != nil { t.Fatalf("activate world: %v", err) }
	pkg, err := store.PublishScenePackage(ctx, ownerID, w.ID, PublishScenePackageInput{
		SceneID:"presence-test", Version:"1", Name:"Presence Test",
		ManifestURL:"https://assets.example.test/presence/manifest.json",
		ManifestSHA256:"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	if err != nil { t.Fatalf("publish scene package: %v", err) }

	restrictedPackage, err := store.PublishScenePackage(ctx, ownerID, w.ID, PublishScenePackageInput{
		SceneID:"entitlement-test", Version:"1", Name:"Entitlement Test",
		ManifestURL:"https://assets.example.test/entitlement/manifest.json",
		ManifestSHA256:"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		AccessPolicy:"entitlement",
	})
	if err != nil { t.Fatalf("publish entitlement-gated package: %v", err) }
	if _, err := store.EnterWorld(ctx, visitorID, w.ID, EnterWorldInput{ScenePackageID:restrictedPackage.ID, RoomKey:"private", ProtocolVersion:runtimeProtocolVersion}); !errors.Is(err, ErrRuntimeAccess) {
		t.Fatalf("visitor without scene entitlement must not enter: %v", err)
	}
	if _, err := store.GrantScenePackageAccess(ctx, ownerID, w.ID, restrictedPackage.ID, visitorID, nil); err != nil {
		t.Fatalf("grant scene entitlement: %v", err)
	}
	privateEntry, err := store.EnterWorld(ctx, visitorID, w.ID, EnterWorldInput{ScenePackageID:restrictedPackage.ID, RoomKey:"private", ProtocolVersion:runtimeProtocolVersion})
	if err != nil { t.Fatalf("visitor with scene entitlement should enter: %v", err) }
	if err := store.RevokeScenePackageAccess(ctx, ownerID, w.ID, restrictedPackage.ID, visitorID); err != nil { t.Fatalf("revoke scene entitlement: %v", err) }
	privatePrincipal := PresencePrincipal{WorldInstanceID:privateEntry.WorldInstanceID, SessionID:privateEntry.SessionID, UserID:visitorID}
	if err := store.RenewWorldSession(ctx, privatePrincipal); !errors.Is(err, ErrRuntimeAccess) { t.Fatalf("revoked scene entitlement must block heartbeat renewal: %v", err) }
	if _, err := store.ResumeWorldSession(ctx, privateEntry.SessionID, visitorID); !errors.Is(err, ErrRuntimeAccess) { t.Fatalf("revoked scene entitlement must block session resume: %v", err) }
	if _, err := store.ListEntities(ctx, visitorID, privateEntry.WorldInstanceID); !errors.Is(err, ErrEntityForbidden) {
		t.Fatalf("revoked scene entitlement must block entity-list reads on an existing session: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO world_instance_audio_state(instance_id) VALUES($1) ON CONFLICT(instance_id) DO NOTHING`, privateEntry.WorldInstanceID); err != nil {
		t.Fatalf("seed private room audio state: %v", err)
	}
	if _, err := store.GetRoomAudioState(ctx, visitorID, privateEntry.WorldInstanceID); !errors.Is(err, ErrRoomAudioForbidden) {
		t.Fatalf("revoked scene entitlement must block room-audio reads on an existing session: %v", err)
	}
	if err := store.SaveWorldSessionCheckpoint(ctx, privateEntry.SessionID, visitorID, WorldSessionCheckpointInput{
		Rotation: [4]float64{0, 0, 0, 1},
	}); !errors.Is(err, ErrRuntimeAccess) {
		t.Fatalf("revoked scene entitlement must block checkpoint writes on an existing session: %v", err)
	}
	if _, err := store.CreateRuntimeSnapshot(ctx, visitorID, privateEntry.WorldInstanceID); !errors.Is(err, ErrRuntimeSnapshotForbidden) {
		t.Fatalf("revoked scene entitlement must block snapshot creation on an existing session: %v", err)
	}
	if _, err := store.GetLatestRuntimeSnapshot(ctx, privateEntry.SessionID, visitorID); !errors.Is(err, ErrRuntimeSnapshotForbidden) {
		t.Fatalf("revoked scene entitlement must block snapshot reads on an existing session: %v", err)
	}

	input := EnterWorldInput{ScenePackageID:pkg.ID, RoomKey:"main", ClientBuild:"integration-test", ProtocolVersion:runtimeProtocolVersion}
	first, err := store.EnterWorld(ctx, ownerID, w.ID, input)
	if err != nil { t.Fatalf("owner enter: %v", err) }
	second, err := store.EnterWorld(ctx, visitorID, w.ID, input)
	if err != nil { t.Fatalf("visitor enter: %v", err) }
	if first.WorldInstanceID != second.WorldInstanceID { t.Fatalf("users resolved to different instances: %s != %s", first.WorldInstanceID, second.WorldInstanceID) }
	if first.SessionID == second.SessionID { t.Fatal("different users received the same session id") }

	// A terrain edit is replicated as a bounded, durable invalidation to each
	// running instance of the world, not just the instance performing the edit.
	otherRoom, err := store.EnterWorld(ctx, ownerID, w.ID, EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "side", ClientBuild: "integration-test",
		ProtocolVersion: runtimeProtocolVersion,
	})
	if err != nil { t.Fatalf("enter second room instance: %v", err) }
	if otherRoom.WorldInstanceID == first.WorldInstanceID {
		t.Fatal("different room keys must resolve to different instances")
	}
	replicator := TerrainReplication{DB: db, Hub: NewPresenceHub()}
	if err := replicator.PublishTerrainChunkUpdated(ctx, ownerID, w.ID, -1, 2, 7, 2, 10, 10); err != nil {
		t.Fatalf("publish terrain update: %v", err)
	}
	for _, instanceID := range []string{first.WorldInstanceID, otherRoom.WorldInstanceID} {
		var eventCount int
		var eventPayload []byte
		if err := db.QueryRowContext(ctx, `SELECT count(*), (array_agg(payload))[1] FROM world_instance_events
			WHERE instance_id = $1 AND event_type = 'terrain.chunk.updated'`, instanceID).Scan(&eventCount, &eventPayload); err != nil {
			t.Fatalf("read terrain event for instance %s: %v", instanceID, err)
		}
		if eventCount != 1 { t.Fatalf("instance %s terrain event count = %d, want 1", instanceID, eventCount) }
		var payload terrainChunkUpdatedPayload
		if err := json.Unmarshal(eventPayload, &payload); err != nil { t.Fatalf("decode terrain event payload: %v", err) }
		if payload.WorldID != w.ID || payload.ChunkX != -1 || payload.ChunkY != 2 || payload.TerrainVersion != 7 || !payload.FetchRequired {
			t.Fatalf("unexpected terrain invalidation payload for %s: %+v", instanceID, payload)
		}
	}

	audioMutation, err := store.SetRoomAudioState(ctx, ownerID, first.WorldInstanceID, RoomAudioInput{
		ExpectedRevision: 1, AudioURL: "https://media.example.test/room.mp3", Playing: true, SeekMS: 125000, Volume: 0.7,
	})
	if err != nil { t.Fatalf("owner updates shared room audio: %v", err) }
	if audioMutation.State.Revision != 2 || audioMutation.Sequence < 1 { t.Fatalf("unexpected room audio revision/sequence: %+v", audioMutation) }
	visitorAudio, err := store.GetRoomAudioState(ctx, visitorID, first.WorldInstanceID)
	if err != nil { t.Fatalf("visitor reads shared room audio: %v", err) }
	if visitorAudio.AudioURL != audioMutation.State.AudioURL || visitorAudio.SeekMS != 125000 || visitorAudio.Volume != 0.7 {
		t.Fatalf("visitor did not read committed room audio state: %+v", visitorAudio)
	}
	if _, err := store.SetRoomAudioState(ctx, visitorID, first.WorldInstanceID, RoomAudioInput{
		ExpectedRevision: 2, AudioURL: "https://media.example.test/other.mp3", Playing: true, Volume: 0.5,
	}); !errors.Is(err, ErrRoomAudioForbidden) { t.Fatalf("non-owner cannot change room audio: %v", err) }
	if _, err := store.SetRoomAudioState(ctx, ownerID, first.WorldInstanceID, RoomAudioInput{
		ExpectedRevision: 1, AudioURL: "https://media.example.test/stale.mp3", Playing: true, Volume: 0.5,
	}); !errors.Is(err, ErrRoomAudioRevision) { t.Fatalf("stale room audio revision must conflict: %v", err) }


	if _, err := store.ConsumeWorldSessionTicket(ctx, first.WSTicket, "22222222-2222-4222-8222-222222222222"); !errors.Is(err, ErrRuntimeTicket) {
		t.Fatalf("ticket must not be consumable on a different instance: %v", err)
	}
	one, err := store.ConsumeWorldSessionTicket(ctx, first.WSTicket, first.WorldInstanceID)
	if err != nil { t.Fatalf("consume first websocket ticket: %v", err) }
	two, err := store.ConsumeWorldSessionTicket(ctx, second.WSTicket, second.WorldInstanceID)
	if err != nil { t.Fatalf("consume second websocket ticket: %v", err) }
	if one.WorldInstanceID != two.WorldInstanceID || one.UserID != ownerID || two.UserID != visitorID {
		t.Fatalf("ticket identities do not match shared instance: first=%+v second=%+v", one, two)
	}
	if err := store.RenewWorldSession(ctx, one); err != nil {
		t.Fatalf("renew active owner session: %v", err)
	}
	var leaseHasFreshWindow bool
	if err := db.QueryRowContext(ctx, `SELECT lease_expires_at > now() + interval '80 seconds' FROM world_sessions WHERE id = $1`, one.SessionID).Scan(&leaseHasFreshWindow); err != nil {
		t.Fatalf("read renewed session lease: %v", err)
	}
	if !leaseHasFreshWindow { t.Fatal("session renewal did not extend the lease by approximately 90 seconds") }
	if _, err := store.ConsumeWorldSessionTicket(ctx, first.WSTicket, first.WorldInstanceID); err == nil {
		t.Fatal("websocket ticket must be single-use")
	}

	if _, err := store.AddMember(ctx, ownerID, w.ID, visitorID, "editor"); err != nil {
		t.Fatalf("grant editor role: %v", err)
	}
	offlineEditorID := createUser("runtime-offline-editor")
	if _, err := store.AddMember(ctx, ownerID, w.ID, offlineEditorID, "editor"); err != nil {
		t.Fatalf("grant offline editor role: %v", err)
	}
	if _, err := store.CreateEntity(ctx, offlineEditorID, first.WorldInstanceID, CreateEntityInput{
		EntityType: "primitive",
		Transform: EntityTransform{Position: [3]float64{1, 2, 3}, Rotation: [4]float64{0, 0, 0, 1}, Scale: [3]float64{1, 1, 1}},
		Components: []byte(`{"shape":"cube"}`),
	}); !errors.Is(err, ErrEntityForbidden) {
		t.Fatalf("editor without active world session must be rejected, got %v", err)
	}
	created, err := store.CreateEntity(ctx, ownerID, first.WorldInstanceID, CreateEntityInput{
		EntityType:"primitive",
		Transform:EntityTransform{Position:[3]float64{1,2,3},Rotation:[4]float64{0,0,0,1},Scale:[3]float64{1,1,1}},
		Components:[]byte(`{"shape":"cube"}`),
	})
	if err != nil { t.Fatalf("create persistent entity: %v",err) }
	moved := EntityTransform{Position:[3]float64{4,5,6},Rotation:[4]float64{0,0,0,1},Scale:[3]float64{2,2,2}}
	updated, err := store.UpdateEntity(ctx,visitorID,first.WorldInstanceID,created.Entity.ID,UpdateEntityInput{BaseRevision:1,Transform:&moved})
	if err != nil { t.Fatalf("update entity as editor: %v",err) }
	if updated.Entity.Revision != 2 || updated.Sequence != created.Sequence+1 {
		t.Fatalf("unexpected entity revision/sequence: %+v",updated)
	}
	if _, err := store.UpdateEntity(ctx,ownerID,first.WorldInstanceID,created.Entity.ID,UpdateEntityInput{BaseRevision:1,Transform:&moved}); !errors.Is(err,ErrEntityRevision) {
		t.Fatalf("stale edit should conflict, got %v",err)
	}
	deleted, err := store.DeleteEntity(ctx,ownerID,first.WorldInstanceID,created.Entity.ID,2)
	if err != nil { t.Fatalf("delete entity: %v",err) }
	if deleted.Entity.Revision != 3 { t.Fatalf("delete should advance revision to 3, got %d",deleted.Entity.Revision) }

	// A fresh database connection must observe the committed entity and event log.
	reopened, err := platform.OpenDatabase(ctx,dsn)
	if err != nil { t.Fatalf("open fresh database connection: %v",err) }
	defer reopened.Close()
	var persistedRevision int64
	var persistedTransform []byte
	if err := reopened.QueryRowContext(ctx,`SELECT revision, transform FROM world_entities WHERE id=$1`,created.Entity.ID).Scan(&persistedRevision,&persistedTransform); err != nil {
		t.Fatalf("read persisted entity from fresh connection: %v",err)
	}
	var decodedTransform EntityTransform
	if err := json.Unmarshal(persistedTransform,&decodedTransform); err != nil { t.Fatalf("decode persisted transform: %v",err) }
	if persistedRevision != 3 || decodedTransform.Position[0] != 4 {
		t.Fatalf("unexpected persisted entity state: revision=%d transform=%s",persistedRevision,persistedTransform)
	}
	var eventCount int
	if err := reopened.QueryRowContext(ctx,`SELECT count(*) FROM world_instance_events WHERE instance_id=$1 AND entity_id=$2`,first.WorldInstanceID,created.Entity.ID).Scan(&eventCount); err != nil {
		t.Fatalf("read persisted entity event log: %v",err)
	}
	if eventCount != 3 { t.Fatalf("expected create/update/delete event log, got %d",eventCount) }

	// A late heartbeat cannot revive an expired lease.
	if _, err := db.ExecContext(ctx, `UPDATE world_sessions SET joined_at = now() - interval '2 minutes', lease_expires_at = now() - interval '1 second' WHERE id = $1`, one.SessionID); err != nil {
		t.Fatalf("expire owner session for renewal guard test: %v", err)
	}
	if err := store.RenewWorldSession(ctx, one); !errors.Is(err, ErrRuntimeSessionExpired) {
		t.Fatalf("expired session must not be renewed, got %v", err)
	}

	// Leaving is authenticated, idempotent, and revokes unused websocket tickets.
	leaveEntry, err := store.EnterWorld(ctx, visitorID, w.ID, input)
	if err != nil { t.Fatalf("re-enter before leave test: %v", err) }
	if err := store.LeaveWorldSession(ctx, leaveEntry.SessionID, ownerID); !errors.Is(err, ErrRuntimeAccess) {
		t.Fatalf("another user must not leave this session, got %v", err)
	}
	if err := store.LeaveWorldSession(ctx, leaveEntry.SessionID, visitorID); err != nil {
		t.Fatalf("leave own world session: %v", err)
	}
	if err := store.LeaveWorldSession(ctx, leaveEntry.SessionID, visitorID); err != nil {
		t.Fatalf("repeated leave should be idempotent: %v", err)
	}
	if _, err := store.ConsumeWorldSessionTicket(ctx, leaveEntry.WSTicket, leaveEntry.WorldInstanceID); !errors.Is(err, ErrRuntimeTicket) {
		t.Fatalf("leave must revoke outstanding websocket ticket, got %v", err)
	}
	var leftStatus string
	if err := db.QueryRowContext(ctx, `SELECT status FROM world_sessions WHERE id = $1`, leaveEntry.SessionID).Scan(&leftStatus); err != nil {
		t.Fatalf("read left session status: %v", err)
	}
	if leftStatus != "left" { t.Fatalf("expected left session status, got %q", leftStatus) }

	// Checkpoint persistence and authenticated resume issue a fresh one-use ticket.
	recoveryEntry, err := store.EnterWorld(ctx, ownerID, w.ID, input)
	if err != nil { t.Fatalf("enter before checkpoint/resume: %v", err) }
	checkpoint := WorldSessionCheckpointInput{
		Position: [3]float64{12.5, 4.25, 1.75},
		Rotation: [4]float64{0, 0, 0, 0.8},
		Velocity: [3]float64{1.5, -0.5, 0},
		Grounded: true,
	}
	if err := store.SaveWorldSessionCheckpoint(ctx, recoveryEntry.SessionID, visitorID, checkpoint); !errors.Is(err, ErrRuntimeAccess) {
		t.Fatalf("another user must not save a checkpoint: %v", err)
	}
	if err := store.SaveWorldSessionCheckpoint(ctx, recoveryEntry.SessionID, ownerID, checkpoint); err != nil {
		t.Fatalf("save session checkpoint: %v", err)
	}
	resumed, err := store.ResumeWorldSession(ctx, recoveryEntry.SessionID, visitorID)
	if !errors.Is(err, ErrRuntimeAccess) { t.Fatalf("another user must not resume session: %v", err) }
	resumed, err = store.ResumeWorldSession(ctx, recoveryEntry.SessionID, ownerID)
	if err != nil { t.Fatalf("resume active session: %v", err) }
	if resumed.SessionID != recoveryEntry.SessionID || resumed.WorldInstanceID != recoveryEntry.WorldInstanceID {
		t.Fatalf("resume must retain original session and instance: %+v", resumed)
	}
	if resumed.Checkpoint == nil || resumed.Checkpoint.Position != checkpoint.Position ||
		resumed.Checkpoint.Velocity != checkpoint.Velocity || !resumed.Checkpoint.Grounded {
		t.Fatalf("resume did not restore checkpoint: %+v", resumed.Checkpoint)
	}
	if resumed.Checkpoint.Rotation != [4]float64{0, 0, 0, 1} {
		t.Fatalf("checkpoint quaternion was not normalized: %+v", resumed.Checkpoint.Rotation)
	}
	if _, err := store.ConsumeWorldSessionTicket(ctx, recoveryEntry.WSTicket, recoveryEntry.WorldInstanceID); !errors.Is(err, ErrRuntimeTicket) {
		t.Fatalf("resume must revoke the previous unconsumed ticket: %v", err)
	}
	if _, err := store.ConsumeWorldSessionTicket(ctx, resumed.WSTicket, resumed.WorldInstanceID); err != nil {
		t.Fatalf("consume newly issued resume ticket: %v", err)
	}
	if _, err := store.ResumeWorldSession(ctx, leaveEntry.SessionID, visitorID); !errors.Is(err, ErrRuntimeAccess) {
		t.Fatalf("left session must not be resumable: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE world_sessions SET joined_at=now()-interval '2 minutes', lease_expires_at=now()-interval '1 second' WHERE id=$1`, recoveryEntry.SessionID); err != nil {
		t.Fatalf("expire recovery session: %v", err)
	}
	if _, err := store.ResumeWorldSession(ctx, recoveryEntry.SessionID, ownerID); !errors.Is(err, ErrRuntimeSessionExpired) {
		t.Fatalf("expired session must not be revived by resume: %v", err)
	}
}
