# InRealm World Runtime v1 — Contract

**Status:** Draft for implementation. Shared instances, presence, durable scene entities, terrain/water state and room audio are InRealm responsibilities. Avatar movement and presentation remain Second Life responsibilities for this phase.

## 1. Authority boundaries

| System | Authority |
|---|---|
| Second Life | Native SL account/avatar identity, appearance, clothing, HUD, inventory, IM, friends, avatar transform, locomotion, animation and SL-native world state |
| InRealm | Stable platform identity, world access, instances, sessions, online presence, InRealm entities, terrain/water, room audio, permissions, persistence and durable replication. No Avatar transform, locomotion, physics, animation or Avatar-state replication. |
| InRealm-capable Viewer | InRealm mode switch, terrain/water rendering, scene/entity rendering and network client. All other avatar controls and SL-native features remain on the SL Viewer path. |
| Object storage | Immutable scene and asset bytes |

InRealm does not own or replicate Avatar transforms. Avatar movement, camera-relative controls, flight, animation and appearance remain on the SL-native Viewer/Simulator path. SL UUID may be linked as a verified external identity subject. SL local object IDs, circuit/session IDs and transient avatar object IDs are never InRealm primary keys.

## 2. Domain model

- **World**: durable product space and policy boundary.
- **Scene version**: immutable published static environment and collision-data version.
- **World instance**: one shared running execution. Users entering the same (world_id, scene_package_id, room_key) resolve to the same instance; different room keys may create separate instances.
- **World session**: one authenticated user's membership in an instance, with a renewable presence lease.
- **Entity**: durable InRealm object with stable UUID and monotonic revision.
- **Runtime epoch**: fencing generation incremented when an instance starts a new runtime generation, including sleeping → running wake. Session leases, tickets and ACK state are valid only within their recorded epoch.

Instance resolution is by world + scene package + room key, never by user ID. The default room key is "main". Creation/resolution must be transactional so two simultaneous enters cannot create two active instances for the same room.

## 3. Control-plane REST API

All routes are under /api/v1 and require an InRealm access token. Errors use { "error": { "code": "...", "message": "...", "request_id": "..." } }.

| Method/path | Purpose |
|---|---|
| POST /worlds/{worldID}/enter | Authorize, resolve/create shared instance, create/resume session, issue single-use WebSocket ticket |
| POST /world-sessions/{sessionID}/resume | Resume valid session and rotate ticket |
| DELETE /world-sessions/{sessionID} | Explicit leave and expire presence lease |
| GET /world-sessions/{sessionID} | Read caller's session |
| GET /world-instances/{instanceID}/snapshot | Authoritative initial/recovery snapshot for an authorized member |
| GET /world-instances/{instanceID}/audio-state | Read the current shared room-audio state |
| PUT /world-instances/{instanceID}/audio-state | Replace room-audio state using expected_revision; requires world.audio.manage and broadcasts the accepted state |

Enter request:
```json
{"room_key":"main","client_build":"viewer-build-id","protocol_version":1}
```

Enter response (illustrative):
```json
{"world_session_id":"uuid","world_instance_id":"uuid","runtime_epoch":1,"websocket_url":"wss://host/api/v1/realtime","websocket_ticket":"single-use-short-lived-ticket","ticket_expires_at":"RFC3339","snapshot":{"instance_sequence":1250,"scene_version_id":"uuid","coordinate_system":"declared-by-scene-version","room_audio":{"audio_url":"https://media.example/audio.mp3","playing":true,"seek_ms":125000,"volume":0.7,"revision":3,"updated_at":"RFC3339"}}}
```

Room audio is independent from SL voice/IM and from any SL audio transport. The backend stores only the room's shared playback state; it does not fetch, proxy, transcode or host the media URL. `audio_url` is empty for silence or an HTTPS media URL (maximum 2048 bytes, no credentials/userinfo). `seek_ms` is the playback position at `updated_at`; when `playing=true`, clients advance it using server time. `volume` is a normalized 0.0–1.0 value. The Viewer loads the media directly and must not send the URL to InRealm as an instruction to fetch it.

Ticket is single-use, short-lived, scoped to user/session/instance/runtime epoch/protocol; store only its hash and consume atomically. Ticket consumption must match both the session epoch and current instance epoch. It is not an SL token. Never put bearer tokens in URLs or logs.

Scene versions are immutable. Each instance pins one scene version including collision data. Publishing a new version does not silently mutate active instances. Lifecycle: starting → running → sleeping; stopping/failed are exceptional states. Runtime lease + epoch fence stale workers. Sleep only after sessions expire and durable edits commit. A sleeping → running wake increments runtime_epoch in the instance upsert transaction, revokes live sessions and unconsumed tickets from older epochs, and issues a new session for the entering user. Avatar state is never stored or restored. Durable instance snapshots and event sequence remain valid across epochs; do not reset the sequence or discard committed world state.

## 4. WebSocket protocol v1

Endpoint: wss://host/api/v1/realtime. First frame authenticates the single-use ticket. Reject expired/reused/mismatched tickets and unsupported protocol versions. Enforce message size/rate limits, ping/pong, write deadlines and bounded outbound queues.

Common envelope:
```json
{"v":1,"type":"client.ready","message_id":"uuid","world_id":"uuid","instance_id":"uuid","session_id":"uuid","sent_at":"RFC3339","payload":{"last_server_seq":1250}}
```
Server messages also carry server_seq, server_tick and runtime_epoch. IDs in the envelope are checked against the authenticated ticket; client cannot switch scope by editing them. Server sequence/time are authoritative; client timestamp is diagnostic only.

### Client → server
| Type | Payload and rules |
|---|---|
| client.ready | last_server_seq, optional cached scene version; server sends snapshot or deltas |
| entity.create | op_id, asset_id, entity_type, initial transform and allowlisted properties |
| entity.transform.preview | op_id, entity_id, base_revision, proposed transform; ephemeral only |
| entity.transform.commit | op_id, entity_id, base_revision, transform; permission + revision check, persist before broadcast |
| entity.delete | op_id, entity_id, base_revision; writes tombstone |
| entity.property.patch | op_id, entity_id, base_revision, allowlisted property patch |
| session.ack | sequence; acknowledges the highest durably received server sequence, never authority |
| room.audio.set | expected_revision, audio_url, playing, seek_ms, volume; requires world.audio.manage, persists before broadcast and rejects stale revisions |
| session.heartbeat | Liveness only; renews the authenticated session lease and refreshes online presence. WebSocket ping/pong frames provide transport-level liveness. |

### Server → client
| Type | Purpose |
|---|---|
| session.accepted | Session/instance/epoch accepted |
| room.audio.state | Full authoritative audio_url/playing/seek_ms/volume/revision/updated_at state; sent in initial snapshot and broadcast after accepted changes |
| world.snapshot.begin/chunk/end | Atomic initial/recovery snapshot and cursor |
| presence.joined/left | User/session online status only; contains no Avatar transform or presentation frame. `presence.heartbeat` is backend-to-backend lease metadata and is not broadcast to Viewer clients. |
| entity.created/updated/deleted | Durable entity state/tombstone, revision and instance sequence |
| entity.preview | Ephemeral collaborative transform preview with expiry |
| command.accepted/rejected | Idempotent operation result or stable error/revision; unsupported message types are rejected with `unsupported_message_type` |
| session.ack.ack | Highest accepted durable event acknowledgement |
| session.heartbeat.ack | Confirms session lease renewal |
| replication.delta | Ordered events between sequence cursors |
| runtime.resync_required | Snapshot required after gap/overflow/epoch change |
| session.revoked | Session/access ended |
| server.pong | Liveness |

Unknown types/fields in strict commands, oversized payloads and unsupported versions are rejected. Protocol changes require explicit compatibility policy.

## 5. Avatar boundary for this release

Second Life remains the sole authority for Avatar identity, transform, locomotion, physics, animation, appearance and Avatar-to-Avatar movement/presentation. The SL Viewer continues to handle native walking, running, flying, camera controls and all existing SL interaction paths.

InRealm stores only authenticated world-session membership and online presence (`presence.joined`, `presence.left`, `presence.heartbeat`). It must not accept `avatar.state`, `movement.input` or equivalent Avatar transform/locomotion commands; must not retain per-session Avatar frames in the PresenceHub; and must not relay Avatar transform, rotation, velocity, grounded or animation state through PostgreSQL NOTIFY or another transient fanout channel. Unknown WebSocket message types are rejected with `command.rejected`.

This boundary is intentional, not a temporary fallback. A future SL–InRealm Avatar compatibility design must be specified separately and must not silently reintroduce Avatar ownership into the current runtime contract.

## 6. Entity authority and editing

Entity has stable UUID, world/instance, owner, asset reference, transform, allowlisted components, permissions, revision and timestamps.

- Create/delete/committed transform/property changes are durable commands.
- Preview is ephemeral, permission-checked and expires; it is never saved.
- Commit requires base_revision == current revision; otherwise reject revision_conflict and return current revision/cursor.
- Every operation has idempotent op_id. Replay returns original result, never duplicate mutation.
- Server checks membership, capability, entity scope, asset authorization, quotas, finite numeric values, bounds, scale and component schema.
- Entity mutation, revision increment, op idempotency record and ordered event are committed in one PostgreSQL transaction. Allocate the next instance sequence by atomically incrementing world_instances.last_event_sequence inside that same transaction; do not use a process-local counter. Broadcast only after commit.
- Delete creates a tombstone; physical cleanup is asynchronous.
- Undo is a new compensating command, not history rewriting. Optional edit leases improve UX but never replace authorization/revision checks.

## 7. PostgreSQL logical schema

PostgreSQL is durable system of record. UUIDs are generated by server/database. Enforce world/instance/session consistency with composite foreign keys. For example, add a unique key on world_instances (id, world_id), then reference (instance_id, world_id) from sessions/entities so an instance cannot be attached to the wrong world.

### world_instances
id UUID PK; world_id FK; room_key; scene_version_id FK; status (starting/running/sleeping/stopping/failed); runtime_epoch BIGINT; runtime_owner_id; runtime_lease_expires_at; last_event_sequence BIGINT; created_at/started_at/last_activity_at/updated_at. Enforce one active instance per (world_id, scene_package_id, room_key) transactionally (partial unique index or room-slot row).

### world_sessions
id UUID PK; world_id FK; instance_id FK; user_id FK; runtime_epoch BIGINT; status (active/suspended/left/revoked); joined_at/last_seen_at/lease_expires_at; last_ack_server_sequence; client_build; protocol_version. Index active leases by instance and expiry. Runtime epoch must match the owning instance for ticket consumption, heartbeat renewal, ACK and replay.


### world_entities
id UUID PK; world_id FK; instance_id FK; owner_user_id FK nullable; asset_id nullable; entity_type; transform JSONB; components JSONB; permissions JSONB; revision BIGINT; created_at/updated_at/deleted_at. Index active entities by instance. Apply strict size/schema bounds.

### world_instance_events
instance_id FK; sequence BIGINT; event_id UUID; op_id UUID nullable; event_type; actor_user_id; entity_id; payload JSONB; created_at. PK(instance_id, sequence), unique event_id, unique (instance_id, op_id) when op_id non-null. Used for ordered deltas, idempotency and recovery.

### world_instance_snapshots
id UUID PK; instance_id FK; through_sequence BIGINT; snapshot_format_version; snapshot JSONB or object-storage reference; digest; created_at. Snapshot cursor is atomic.

### supporting tables
Existing external identity linking tables/repositories remain canonical; do not create a duplicate identity-link table. Verify the provider subject before linking.
world_session_tickets: ticket_hash, session_id, instance_id, user_id, runtime_epoch, expires_at, consumed_at; consume atomically. A ticket is accepted only when ticket and session epochs both match world_instances.runtime_epoch. A wake revokes prior-generation active/suspended sessions and unconsumed tickets.
Existing world_memberships and authorization_grants remain role/capability foundations. Define explicit capabilities: world.enter, world.audio.manage, entity.create, entity.edit, entity.delete, scene.publish, world.admin.

Presence/socket maps are in memory initially. Redis is optional until multiple gateway/runtime processes need shared leases/fanout. Do not persist Avatar movement frames or transforms. Persist entity edits immediately.

## 8. AOI, persistence and recovery

Start with a uniform spatial grid, not an octree. Server computes AOI from entity visibility policy and scene scope; Avatar AOI and Avatar position are owned by Second Life. Snapshot covers authorized AOI plus sequence cursor. AOI expansion is server-controlled. Delta gaps, queue overflow or epoch change force resync. Durable entity events must never be silently dropped.

Runtime memory is a working set, not durable truth. Entity revision, idempotency and event sequence commit atomically. Publish after commit through an outbox/durable poller. Runtime lease and epoch fence stale workers. Restart loads snapshot then replays events; validates scene/event schema versions. Session reconnect restores membership and rotates a WebSocket ticket only; it does not restore Avatar movement state.

## 9. Security and operations

Every command checks authenticated session, current membership and capability. Enforce rate limits for edit/preview/entry; finite numbers; normalized quaternion; positive bounded scale; coordinate bounds; entity/asset quotas; TLS; secret rotation; audit; metrics; trace IDs and redaction. Redis is not required for the first single-node runtime. No external payment provider: initial purchase/payment remains in SL and world runtime cannot depend on billing webhooks.

## 10. First-release acceptance gates

1. Two authenticated users entering the same world + scene package + room key receive the same instance ID.
2. Different private room keys produce separate instances.
3. Users receive each other's online/offline session presence without InRealm Avatar transform or locomotion replication.
4. `avatar.state`, `movement.input` and equivalent Avatar-state messages are rejected and are never fanned out.
5. One user creates an entity and the other receives it.
6. Transform preview is visible to authorized peers; commit persists a new revision.
7. Unauthorized create/edit/delete is rejected by server.
8. Replayed op_id does not duplicate; stale base_revision is rejected.
9. Terrain and water mutations persist with ordered durable events.
10. After leave and sleep, later entry restores durable scene state.
11. Disconnect/reconnect and runtime restart resync without state divergence.
12. Switching to SL leaves SL-native movement, camera, Avatar and object state untouched.

These are target tests, not claims of current implementation.
