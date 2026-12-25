package world

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLStoreRuntimeEventAckAndReplay(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	var userID string
	if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("event-recovery-%s@example.test", suffix), "Event Recovery").Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	store := SQLStore{DB:db}
	world, err := store.Create(ctx, userID, CreateInput{
		Slug:"event-recovery-"+time.Now().UTC().Format("20060102150405"),
		Name:"Event Recovery", Type:TypeResident, Visibility:VisibilityPublic,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, userID, world.ID, UpdateInput{State:&active}); err != nil { t.Fatalf("activate world: %v", err) }
	pkg, err := store.PublishScenePackage(ctx, userID, world.ID, PublishScenePackageInput{
		SceneID:"event-recovery", Version:"1", Name:"Event Recovery",
		ManifestURL:"https://assets.example.test/event-recovery/manifest.json",
		ManifestSHA256:"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
	})
	if err != nil { t.Fatalf("publish package: %v", err) }
	entry, err := store.EnterWorld(ctx, userID, world.ID, EnterWorldInput{ScenePackageID:pkg.ID, RoomKey:"main", ProtocolVersion:runtimeProtocolVersion})
	if err != nil { t.Fatalf("enter world: %v", err) }

	for i := 0; i < 3; i++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil { t.Fatalf("begin event tx: %v", err) }
		sequence, err := nextEntitySequence(ctx, tx, entry.WorldInstanceID)
		if err != nil { _ = tx.Rollback(); t.Fatalf("allocate event sequence: %v", err) }
		if _, err := tx.ExecContext(ctx, `INSERT INTO world_instance_events(instance_id,sequence,event_type,payload)
			VALUES($1,$2,'test.recovery',$3::jsonb)`, entry.WorldInstanceID, sequence, fmt.Sprintf(`{"n":%d}`, i)); err != nil {
			_ = tx.Rollback(); t.Fatalf("insert event: %v", err)
		}
		if err := tx.Commit(); err != nil { t.Fatalf("commit event: %v", err) }
	}

	page, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, 0, 2)
	if err != nil { t.Fatalf("replay first page: %v", err) }
	if len(page.Events) != 2 || !page.HasMore || page.NextAfterSequence != 2 || page.LatestSequence != 3 {
		t.Fatalf("unexpected first replay page: %+v", page)
	}
	page, err = store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, page.NextAfterSequence, 2)
	if err != nil { t.Fatalf("replay second page: %v", err) }
	if len(page.Events) != 1 || page.HasMore || page.Events[0].Sequence != 3 {
		t.Fatalf("unexpected second replay page: %+v", page)
	}

	entity, err := store.CreateEntity(ctx, userID, entry.WorldInstanceID, CreateEntityInput{
		EntityType:"primitive",
		Transform:EntityTransform{Position:[3]float64{1,2,3}, Rotation:[4]float64{0,0,0,1}, Scale:[3]float64{1,1,1}},
	})
	if err != nil { t.Fatalf("create snapshot entity: %v", err) }
	if _, err := store.SetRoomAudioState(ctx, userID, entry.WorldInstanceID, RoomAudioInput{
		ExpectedRevision:1, AudioURL:"https://media.example.test/snapshot.mp3", Playing:false, SeekMS:0, Volume:0.5,
	}); err != nil { t.Fatalf("create snapshot audio state: %v", err) }
	if _, err := db.ExecContext(ctx, `INSERT INTO world_terrain_chunks
		(world_id,chunk_x,chunk_y,samples_per_side,chunk_world_size,sample_spacing,elevations,updated_by)
		VALUES($1,0,0,2,1,1,'[0,1,2,3]'::jsonb,$2)`, world.ID, userID); err != nil {
		t.Fatalf("create snapshot terrain chunk: %v", err)
	}
	snapshot, err := store.CreateRuntimeSnapshot(ctx, userID, entry.WorldInstanceID)
	if err != nil { t.Fatalf("create runtime snapshot: %v", err) }
	if snapshot.ThroughSequence != entity.Sequence+1 { t.Fatalf("snapshot sequence %d does not include entity/audio events", snapshot.ThroughSequence) }
	var snapshotPayload RuntimeSnapshotPayload
	if err := json.Unmarshal(snapshot.SnapshotPayload, &snapshotPayload); err != nil { t.Fatalf("decode runtime snapshot: %v", err) }
	if len(snapshotPayload.Entities) != 1 || snapshotPayload.Entities[0].ID != entity.Entity.ID ||
		snapshotPayload.RoomAudio == nil || snapshotPayload.RoomAudio.AudioURL != "https://media.example.test/snapshot.mp3" ||
		len(snapshotPayload.TerrainChunks) != 1 || snapshotPayload.TerrainChunks[0].Version != 1 {
		t.Fatalf("runtime snapshot omitted authoritative state: %+v", snapshotPayload)
	}
	loadedSnapshot, err := store.GetLatestRuntimeSnapshot(ctx, entry.SessionID, userID)
	if err != nil { t.Fatalf("read latest runtime snapshot: %v", err) }
	if loadedSnapshot.ID != snapshot.ID || loadedSnapshot.PayloadSHA256 != snapshot.PayloadSHA256 {
		t.Fatalf("loaded snapshot differs from created snapshot: %+v", loadedSnapshot)
	}
	wirePayload, err := json.Marshal(loadedSnapshot.SnapshotPayload)
	if err != nil { t.Fatalf("marshal compact snapshot wire payload: %v", err) }
	wireSum := sha256.Sum256(wirePayload)
	if loadedSnapshot.PayloadSHA256Wire == "" ||
		loadedSnapshot.PayloadSHA256Wire != hex.EncodeToString(wireSum[:]) {
		t.Fatalf("wire checksum mismatch: got=%q want=%q", loadedSnapshot.PayloadSHA256Wire, hex.EncodeToString(wireSum[:]))
	}

	// The scheduled path only writes a checkpoint after the configured event
	// delta is reached, then suppresses redundant checkpoints at the same seq.
	snapshotTx, err := db.BeginTx(ctx, nil)
	if err != nil { t.Fatalf("begin scheduled snapshot event: %v", err) }
	scheduledSequence, err := nextEntitySequence(ctx, snapshotTx, entry.WorldInstanceID)
	if err != nil { _ = snapshotTx.Rollback(); t.Fatalf("allocate scheduled snapshot event: %v", err) }
	if _, err := snapshotTx.ExecContext(ctx, `INSERT INTO world_instance_events(instance_id,sequence,event_type,payload)
		VALUES($1,$2,'test.snapshot.scheduler','{}'::jsonb)`, entry.WorldInstanceID, scheduledSequence); err != nil {
		_ = snapshotTx.Rollback(); t.Fatalf("insert scheduled snapshot event: %v", err)
	}
	if err := snapshotTx.Commit(); err != nil { t.Fatalf("commit scheduled snapshot event: %v", err) }
	scheduledSnapshot, created, err := store.CreateScheduledRuntimeSnapshot(ctx, entry.WorldInstanceID, 1)
	if err != nil || !created { t.Fatalf("scheduled snapshot should be created: created=%v err=%v", created, err) }
	if scheduledSnapshot.ThroughSequence != scheduledSequence { t.Fatalf("scheduled snapshot sequence=%d want %d", scheduledSnapshot.ThroughSequence, scheduledSequence) }
	if _, created, err := store.CreateScheduledRuntimeSnapshot(ctx, entry.WorldInstanceID, 1); err != nil || created {
		t.Fatalf("scheduler must not duplicate a checkpoint without new events: created=%v err=%v", created, err)
	}
	snapshot = scheduledSnapshot

	// Retention must wait for all three independent safety conditions:
	// a usable snapshot, every live Viewer ACK, and every node dispatcher cursor.
	watermarks, err := store.RuntimeEventRetentionWatermarks(ctx)
	if err != nil { t.Fatalf("read initial retention watermark: %v", err) }
	findWatermark := func(items []RuntimeEventRetentionWatermark) RuntimeEventRetentionWatermark {
		for _, item := range items { if item.WorldInstanceID == entry.WorldInstanceID { return item } }
		t.Fatalf("retention watermark missing instance %s", entry.WorldInstanceID)
		return RuntimeEventRetentionWatermark{}
	}
	initialWatermark := findWatermark(watermarks)
	if initialWatermark.SafeThroughSequence != 0 || initialWatermark.ActiveSessionAck != 0 {
		t.Fatalf("unacknowledged active session must block retention: %+v", initialWatermark)
	}
	if deleted, safe, err := store.PruneRuntimeEvents(ctx, entry.WorldInstanceID); err != nil || deleted != 0 || safe != 0 {
		t.Fatalf("missing dispatcher cursor and active ACK must block deletion: deleted=%d safe=%d err=%v", deleted, safe, err)
	}
	if _, err := store.AcknowledgeRuntimeEvents(ctx, entry.SessionID, userID, scheduledSequence); err != nil {
		t.Fatalf("acknowledge runtime events for retention test: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO world_runtime_dispatch_cursors(node_id,instance_id,last_sequence)
		VALUES('retention-node-a',$1,$2)`, entry.WorldInstanceID, scheduledSequence); err != nil {
		t.Fatalf("insert first retention dispatcher cursor: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO world_runtime_dispatch_cursors(node_id,instance_id,last_sequence)
		VALUES('retention-node-b',$1,$2)`, entry.WorldInstanceID, scheduledSequence-1); err != nil {
		t.Fatalf("insert lagging retention dispatcher cursor: %v", err)
	}
	watermarks, err = store.RuntimeEventRetentionWatermarks(ctx)
	if err != nil { t.Fatalf("read lagging-node retention watermark: %v", err) }
	laggingWatermark := findWatermark(watermarks)
	if laggingWatermark.SafeThroughSequence != scheduledSequence-1 {
		t.Fatalf("lagging dispatcher must constrain retention watermark: %+v", laggingWatermark)
	}
	if _, err := db.ExecContext(ctx, `UPDATE world_runtime_dispatch_cursors SET last_sequence=$2,updated_at=now()
		WHERE node_id='retention-node-b' AND instance_id=$1`, entry.WorldInstanceID, scheduledSequence); err != nil {
		t.Fatalf("advance lagging retention dispatcher cursor: %v", err)
	}
	watermarks, err = store.RuntimeEventRetentionWatermarks(ctx)
	if err != nil { t.Fatalf("read fully acknowledged retention watermark: %v", err) }
	readyWatermark := findWatermark(watermarks)
	if readyWatermark.SafeThroughSequence != scheduledSequence ||
		readyWatermark.LatestSnapshotSequence != scheduledSequence ||
		readyWatermark.ActiveSessionAck != scheduledSequence ||
		readyWatermark.DispatcherCursor != scheduledSequence {
		t.Fatalf("expected retention watermark to advance only after all barriers: %+v", readyWatermark)
	}

	// A retention gap must stop replay rather than silently returning a partial
	// stream that could leave the Viewer with an inconsistent state.
	if _, err := db.ExecContext(ctx, `DELETE FROM world_instance_events WHERE instance_id=$1 AND sequence=1`, entry.WorldInstanceID); err != nil {
		t.Fatalf("simulate expired event history: %v", err)
	}
	gap, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, 0, 10)
	if err != nil { t.Fatalf("replay across retained-history gap: %v", err) }
	if !gap.SnapshotRequired || !gap.SnapshotAvailable || gap.SnapshotThroughSequence != snapshot.ThroughSequence || gap.OldestSequence != 2 || len(gap.Events) != 0 {
		t.Fatalf("expected snapshot-required response for event gap, got %+v", gap)
	}

	// Also detect an interior gap even when the oldest retained event is the
	// expected first sequence. A MIN(sequence)-only check would miss this case.
	if _, err := db.ExecContext(ctx, `INSERT INTO world_instance_events(instance_id,sequence,event_type,payload)
		VALUES($1,1,'test.recovery', '{}'::jsonb)`, entry.WorldInstanceID); err != nil {
		t.Fatalf("restore first event for interior-gap test: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM world_instance_events WHERE instance_id=$1 AND sequence=2`, entry.WorldInstanceID); err != nil {
		t.Fatalf("simulate interior event gap: %v", err)
	}
	interiorGap, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, 0, 10)
	if err != nil { t.Fatalf("replay across interior gap: %v", err) }
	if !interiorGap.SnapshotRequired || !interiorGap.SnapshotAvailable || interiorGap.SnapshotThroughSequence != snapshot.ThroughSequence || interiorGap.OldestSequence != 1 || len(interiorGap.Events) != 0 {
		t.Fatalf("expected snapshot-required response for interior event gap, got %+v", interiorGap)
	}

	// A damaged newest checkpoint must not prevent recovery from an older
	// checksum-valid checkpoint. Restore the payload afterward so the later
	// destructive-retention assertions continue to exercise the intact latest
	// snapshot path.
	if _, err := db.ExecContext(ctx, `UPDATE world_instance_snapshots
		SET snapshot_payload='{"tampered":true}'::jsonb WHERE id=$1`, snapshot.ID); err != nil {
		t.Fatalf("corrupt newest runtime snapshot for fallback test: %v", err)
	}
	fallbackSnapshot, err := store.GetLatestRuntimeSnapshot(ctx, entry.SessionID, userID)
	if err != nil {
		t.Fatalf("read older checksum-valid runtime snapshot: %v", err)
	}
	if fallbackSnapshot.ID != loadedSnapshot.ID || fallbackSnapshot.ThroughSequence != loadedSnapshot.ThroughSequence {
		t.Fatalf("snapshot retrieval did not fall back to the older intact checkpoint: got=%+v want=%+v", fallbackSnapshot, loadedSnapshot)
	}
	fallbackReplay, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, 0, 10)
	if err != nil {
		t.Fatalf("replay using older checksum-valid snapshot: %v", err)
	}
	if !fallbackReplay.SnapshotRequired || !fallbackReplay.SnapshotAvailable ||
		fallbackReplay.SnapshotThroughSequence != loadedSnapshot.ThroughSequence || len(fallbackReplay.Events) != 0 {
		t.Fatalf("event replay did not advertise the older intact recovery checkpoint: %+v", fallbackReplay)
	}
	corruptWatermarks, err := store.RuntimeEventRetentionWatermarks(ctx)
	if err != nil {
		t.Fatalf("read retention watermark with corrupt newest snapshot: %v", err)
	}
	corruptWatermark := findWatermark(corruptWatermarks)
	if corruptWatermark.LatestSnapshotSequence != loadedSnapshot.ThroughSequence {
		t.Fatalf("retention diagnostics must use the older checksum-valid snapshot: got=%d want=%d", corruptWatermark.LatestSnapshotSequence, loadedSnapshot.ThroughSequence)
	}
	if _, err := db.ExecContext(ctx, `UPDATE world_instance_snapshots
		SET snapshot_payload=$2::jsonb WHERE id=$1`, snapshot.ID, string(snapshot.SnapshotPayload)); err != nil {
		t.Fatalf("restore newest runtime snapshot after fallback test: %v", err)
	}

	// A matching checksum is insufficient when the row advertises a format
	// version that the current server cannot decode. Recovery and retention
	// must both fall back to the older compatible checkpoint.
	if _, err := db.ExecContext(ctx, `UPDATE world_instance_snapshots
		SET snapshot_format_version=snapshot_format_version+100 WHERE id=$1`, snapshot.ID); err != nil {
		t.Fatalf("mark newest runtime snapshot format unsupported: %v", err)
	}
	formatFallback, err := store.GetLatestRuntimeSnapshot(ctx, entry.SessionID, userID)
	if err != nil || formatFallback.ID != loadedSnapshot.ID {
		t.Fatalf("snapshot retrieval must reject unsupported stored format: got=%+v err=%v", formatFallback, err)
	}
	formatReplay, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, 0, 10)
	if err != nil || !formatReplay.SnapshotAvailable || formatReplay.SnapshotThroughSequence != loadedSnapshot.ThroughSequence {
		t.Fatalf("event replay must advertise older compatible snapshot: result=%+v err=%v", formatReplay, err)
	}
	formatWatermarks, err := store.RuntimeEventRetentionWatermarks(ctx)
	if err != nil {
		t.Fatalf("read retention watermark with unsupported newest format: %v", err)
	}
	formatWatermark := findWatermark(formatWatermarks)
	if formatWatermark.LatestSnapshotSequence != loadedSnapshot.ThroughSequence {
		t.Fatalf("retention diagnostics must reject unsupported snapshot format: got=%d want=%d",
			formatWatermark.LatestSnapshotSequence, loadedSnapshot.ThroughSequence)
	}
	_, formatSafeThrough, err := store.PruneRuntimeEvents(ctx, entry.WorldInstanceID)
	if err != nil || formatSafeThrough != loadedSnapshot.ThroughSequence {
		t.Fatalf("destructive retention must use older compatible snapshot: safe=%d want=%d err=%v",
			formatSafeThrough, loadedSnapshot.ThroughSequence, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE world_instance_snapshots
		SET snapshot_format_version=$2 WHERE id=$1`, snapshot.ID, snapshot.SnapshotFormatVersion); err != nil {
		t.Fatalf("restore newest runtime snapshot format version: %v", err)
	}

	ack, err := store.AcknowledgeRuntimeEvents(ctx, entry.SessionID, userID, 2)
	if err != nil || ack != scheduledSequence { t.Fatalf("older ack must preserve retention-test cursor %d, got %d, %v", scheduledSequence, ack, err) }
	ack, err = store.AcknowledgeRuntimeEvents(ctx, entry.SessionID, userID, 1)
	if err != nil || ack != scheduledSequence { t.Fatalf("older ack must not move cursor backwards: %d, %v", ack, err) }
	if _, err := store.AcknowledgeRuntimeEvents(ctx, entry.SessionID, userID, snapshot.ThroughSequence+1); !errors.Is(err, ErrRuntimeAckAhead) {
		t.Fatalf("ack beyond high-water mark must be rejected, got %v", err)
	}
	if _, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, snapshot.ThroughSequence+1, 10); !errors.Is(err, ErrRuntimeAckAhead) {
		t.Fatalf("replay beyond high-water mark must be rejected, got %v", err)
	}

	// The destructive path rechecks the same barriers under the instance lock.
	deleted, safeThrough, err := store.PruneRuntimeEvents(ctx, entry.WorldInstanceID)
	if err != nil { t.Fatalf("prune safely acknowledged event prefix: %v", err) }
	if deleted == 0 || safeThrough != scheduledSequence {
		t.Fatalf("unexpected safe prune result: deleted=%d safe_through=%d want=%d", deleted, safeThrough, scheduledSequence)
	}
	var remaining int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM world_instance_events WHERE instance_id=$1 AND sequence<=$2`,
		entry.WorldInstanceID, safeThrough).Scan(&remaining); err != nil {
		t.Fatalf("count events after safe prune: %v", err)
	}
	if remaining != 0 { t.Fatalf("safe event prefix still contains %d rows", remaining) }
	postPruneReplay, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, safeThrough, 10)
	if err != nil || postPruneReplay.SnapshotRequired || len(postPruneReplay.Events) != 0 {
		t.Fatalf("replay after acknowledged/pruned prefix should remain valid: result=%+v err=%v", postPruneReplay, err)
	}
	// Enter and Resume must return the durable server cursor. Keep this after
	// retention assertions so it does not alter their unacknowledged precondition.
	resumed, err := store.ResumeWorldSession(ctx, entry.SessionID, userID)
	if err != nil { t.Fatalf("resume acknowledged session: %v", err) }
	if resumed.LastAckServerSequence != scheduledSequence {
		t.Fatalf("resume must return durable server ACK cursor %d, got %d", scheduledSequence, resumed.LastAckServerSequence)
	}
	reentered, err := store.EnterWorld(ctx, userID, world.ID, EnterWorldInput{ScenePackageID:pkg.ID, RoomKey:"main", ProtocolVersion:runtimeProtocolVersion})
	if err != nil { t.Fatalf("re-enter acknowledged session: %v", err) }
	if reentered.SessionID != entry.SessionID || reentered.LastAckServerSequence != scheduledSequence {
		t.Fatalf("enter must preserve session and durable ACK cursor %d: %+v", scheduledSequence, reentered)
	}

}
