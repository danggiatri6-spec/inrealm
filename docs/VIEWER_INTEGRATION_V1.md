# Viewer Integration v1 — InRealm HTTP and WebSocket

This is the client-facing protocol checklist. InRealm uses generic UUIDs, HTTPS URLs, JSON and WebSocket messages; it does not parse or store SL private inventory, object, terrain or avatar formats. SL-native identity, appearance, inventory, IM and voice remain in the SL Viewer boundary.

## 1. Native Viewer sign-in (RFC 8628 device authorization)

The Viewer is a public client and has no embedded client secret.

1. Create a device grant with form-encoded POST /api/v1/auth/device/code, sending client_id.
2. Display user_code and open verification_uri in the system browser.
3. The user signs in through the configured OIDC provider and approves the device grant in the browser.
4. Poll form-encoded POST /api/v1/auth/device/token with grant_type=urn:ietf:params:oauth:grant-type:device_code, device_code and client_id.
5. Respect interval; on slow_down, increase the polling interval by five seconds. Stop at expires_in.
6. Keep the short-lived access token in memory. Store the rotating refresh token in the operating system secure credential store. Serialize refresh requests; refresh-token reuse revokes its token family.

The resulting InRealm access token is used only with InRealm APIs. It is not an SL session token and is never sent to the scene origin.

## 2. Scene catalog and private download

1. List packages with GET /api/v1/worlds/{worldID}/scenes.
2. Request a short-lived package capability with POST /api/v1/worlds/{worldID}/scenes/{packageID}/download-grants and Authorization: Bearer <inrealm_access_token>.
3. The response contains a signed grant, audience inrealm-scene-origin, scope scene-package:read, package version and Manifest SHA-256. It expires within five minutes (or earlier if the entitlement expires).
4. Obtain the origin base URL from trusted Viewer/deployment configuration. Never derive it from publisher metadata or a grant response.
5. Fetch:
   - GET /v1/worlds/{worldID}/packages/{packageID}/{version}/manifest
   - GET /v1/worlds/{worldID}/packages/{packageID}/{version}/assets/{relativePath}
6. Send the signed scene grant as Authorization: Bearer <scene_grant> to the origin. Do not forward the InRealm access token. Verify the manifest and every asset SHA-256 before atomically promoting the local cache.

## 3. Enter a shared room

Request: POST /api/v1/worlds/{worldID}/enter with the InRealm access token and JSON body:

~~~json
{
  "scene_package_id": "scene-package-uuid",
  "room_key": "main",
  "client_build": "viewer-build",
  "protocol_version": 1
}
~~~

The response includes world_instance_id, session_id, runtime_epoch, ws_ticket, ws_ticket_expires_at and realtime_path. Users entering the same world, scene package and room key resolve to the same instance.

Connect to wss://<api-host><realtime_path> with Authorization: Bearer <ws_ticket>. The ticket is short-lived and single-use. It is not an SL credential. After connection, the server sends presence and current shared room-audio state. When leaving, call POST /api/v1/sessions/{sessionID}/leave with the InRealm access token; the server marks the session left, revokes unused tickets and closes the active WebSocket.

## 4. WebSocket v1 messages

Client frames are JSON text. All frames include protocol_version: 1 and type. The server binds identity and instance from the consumed ticket; client-supplied user/session/instance IDs never override that binding.

### Client → server

Heartbeat:

~~~json
{"protocol_version":1,"type":"session.heartbeat"}
~~~

Avatar presentation state:

~~~json
{
  "protocol_version": 1,
  "type": "avatar.state",
  "sequence": 42,
  "position": [12.0, 4.0, 1.2],
  "rotation": [0.0, 0.0, 0.0, 1.0],
  "motion_state": "walk",
  "grounded": true
}
~~~

Room audio update (world owner/admin only):

~~~json
{
  "protocol_version": 1,
  "type": "room.audio.set",
  "expected_revision": 3,
  "audio_url": "https://media.example.com/room.mp3",
  "playing": true,
  "seek_ms": 125000,
  "volume": 0.7
}
~~~

The same audio state can be read with GET /api/v1/instances/{instanceID}/audio-state and replaced with PUT /api/v1/instances/{instanceID}/audio-state. Updates use optimistic expected_revision; stale writes are rejected with HTTP 409 or a command.rejected WebSocket event.

### Server → client

Each event has a common envelope:

~~~json
{
  "protocol_version": 1,
  "type": "room.audio.state",
  "world_instance_id": "instance-uuid",
  "session_id": "session-uuid",
  "user_id": "user-uuid",
  "sequence": 1251,
  "revision": 4,
  "at": "2026-12-08T03:00:00Z",
  "payload": {
    "audio_url": "https://media.example.com/room.mp3",
    "playing": true,
    "seek_ms": 125000,
    "volume": 0.7,
    "revision": 4,
    "updated_at": "2026-12-08T03:00:00Z"
  }
}
~~~

Relevant event types: presence.joined, presence.left, avatar.state, room.audio.state, session.heartbeat.ack, session.ack.ack and command.rejected. Durable event sequence values are monotonic per instance; ACK only the highest contiguous sequence the client has fully applied. Duplicate delivery is possible and clients must deduplicate by (world_instance_id, sequence).

For audio synchronization, seek_ms is the cursor at updated_at. When playing=true, clients advance the cursor using server time. Volume is normalized to 0.0–1.0. The Viewer fetches/plays the HTTPS media URL directly; InRealm does not fetch, proxy or transcode it.

## 5. Persistent InRealm entities and Entity event replay

Entities are scoped to a running InRealm world instance and are independent of SL
`LLViewerObject` instances.

- `GET /api/v1/instances/{instanceID}/entities` lists entities for the authenticated active session.
- `POST /api/v1/instances/{instanceID}/entities` creates an entity.
- `PATCH /api/v1/instances/{instanceID}/entities/{entityID}` updates transform and/or components using `base_revision`.
- `DELETE /api/v1/instances/{instanceID}/entities/{entityID}` deletes using `base_revision`, supplied in the JSON body or as `?base_revision=N`.
- `GET /api/v1/instances/{instanceID}/entity-events?after=N&limit=100` returns a bounded page of Entity-only events from the shared per-instance event log. The exclusive cursor defaults to 0; page size defaults to 100 and is capped at 500. The response contains `events`, `next_after` and `has_more`.

Entity event records retain the common world-instance sequence and include `entity_id`,
`revision` and `payload`. Create/update payloads contain the Entity; delete payloads
contain the entity ID and resulting revision. Entity events have an empty `session_id`.
The Entity-only endpoint is a filtered convenience view: it does not provide the
complete durable event stream or an independent retention-gap/snapshot decision.
For complete reconnect recovery, use the session-scoped
`GET /api/v1/world-sessions/{sessionID}/events` endpoint, which checks sequence
continuity and reports `snapshot_required`; do not advance a global applied-event ACK
from the Entity-only filtered response alone.

The current Entity convention uses `entity_type="primitive"` with
`components.primitive_shape` for primitives, or `entity_type="gltf_instance"`
with `components.asset_uri` for glTF instances. Optional material components remain
InRealm-owned JSON; SL object IDs are not Entity IDs.

## 6. Current implementation boundary

The runtime provides shared instance entry, one-use ticket consumption, presence, durable entity replication and validated avatar presentation-state synchronization. Presence join/leave and avatar.state frames use a separate PostgreSQL LISTEN/NOTIFY transient fan-out, so connected processes can relay live updates without writing high-frequency transforms to world_instance_events. When a WebSocket joins, its process sends a targeted presence.snapshot.request; every other listening process replies with its currently connected members and latest avatar frames, targeted only to the requesting process. The requesting process merges these with live events using per-session presence timestamps and avatar sequence numbers, so a delayed pre-leave snapshot cannot resurrect a departed member. Each active session's existing session.heartbeat also refreshes a 90-second transient presence lease across nodes; a process expires remote members and removes their avatar state when those heartbeats stop, preventing ghost avatars after a backend crash. This snapshot is process-local and reflects only currently connected WebSockets; it is not durable authority. PostgreSQL NOTIFY remains best-effort and non-durable: notifications are not replayed after a listener outage or process restart. Each backend process now retries a failed LISTEN connection with exponential backoff (250 ms up to 10 seconds) instead of terminating the API process; transient events emitted during the outage are still lost. After every successful LISTEN (including reconnect), the node republishes a snapshot of its currently connected local members and their latest avatar frames so peers can reconstruct join/avatar state missed during the outage. This is a best-effort re-advertisement, not a durable replay; stale snapshots are still rejected using per-session timestamps and avatar sequences. Presence heartbeats continue refreshing leases, and newly joined clients trigger a fresh targeted snapshot request. This reconnect loop is availability hardening, not durable delivery. The backend exposes `PostgresRuntimeTransientFanout.NotificationQueueUsage(ctx)`, which reads PostgreSQL's database-wide `pg_notification_queue_usage()` fraction (0.0–1.0) for a metrics adapter. Sample it periodically and alert on sustained growth rather than treating a single sample as a failure; this value is shared by all LISTEN/NOTIFY users in the database, not isolated to InRealm. The method is an instrumentation hook only: this release does not yet publish a built-in Prometheus metric or HTTP diagnostics endpoint, and it does not start a background polling goroutine. A reconnecting client must hydrate durable world state and re-announce its current avatar state. The transient channel is for small ephemeral frames, not assets or durable commands. The avatar-state endpoint accepts at most 20 state frames per second per session (50 ms minimum interval) to bound PostgreSQL NOTIFY fan-out load; clients should interpolate between accepted frames. It validates sequence, coordinate/quaternion ranges and a bounded displacement envelope; it is not yet a collision-authoritative movement simulator. Server-side collision, jump/acceleration simulation, AOI and production reconnect/recovery remain separate acceptance gates. Do not treat the current state-sync message as proof that free-roam physics is complete. Reconnect re-advertisement publishes local presence/avatar state in bounded batches of at most 128 sessions per batch; event payloads are copied batch-by-batch and PostgreSQL writes occur outside the PresenceHub lock. This bounds temporary event-copy memory, but the session-ID index for each instance is still collected in memory, and NOTIFY publication remains one event per SQL call. This is not yet a high-cardinality recovery benchmark or a guarantee of bounded recovery time.

## 7. Session checkpoint and reconnect

Before an orderly disconnect (and periodically while active), save the current movement state with:

`POST /api/v1/world-sessions/{sessionID}/checkpoint`

The authenticated session owner submits `position` (3 numbers), `rotation` (x/y/z/w quaternion), `velocity` (3 numbers) and `grounded`. The server bounds all values, normalizes the quaternion and persists the checkpoint only while the session lease is active and the instance is running. The response is `204 No Content`.

To reconnect after a transport interruption, call:

`POST /api/v1/world-sessions/{sessionID}/resume`

Resume retains the original session and instance, requires the same authenticated user and a still-valid lease, revokes any older unused WebSocket tickets, and returns a fresh single-use ticket plus the latest checkpoint (if one exists). Connect to the returned `realtime_path` using the new ticket. A session whose lease has expired, or one that has been left/revoked, cannot be revived; the Viewer must perform a new World Enter flow instead. Resume does not create a new session. The client may replay missed durable events with GET /api/v1/world-sessions/{sessionID}/events?after_sequence={lastAppliedSequence}; responses are paginated (default 100, maximum 500). Persist the client’s highest contiguous applied sequence and send it using the WebSocket session.ack frame (or POST /api/v1/world-sessions/{sessionID}/ack while disconnected). ACKs are monotonic and must never exceed the highest event sequence actually applied by the client. The server verifies that every sequence from after_sequence+1 through the captured high-water mark is present (including interior gaps), and reads the replay page from one repeatable-read database snapshot so concurrent event retention cannot invalidate the gap check. If the server reports snapshot_required, do not apply a partial replay. When snapshot_available is true, download and verify the stored snapshot, replace local durable state and replay after snapshot_through_sequence; otherwise rehydrate authoritative entities, room audio and terrain through their authenticated state APIs.



### Replay/live cutover

To avoid missing events while reconnecting, connect the WebSocket first and buffer its durable events, then fetch replay pages from the last applied sequence. Merge both sources by sequence, discard duplicates and apply only a contiguous sequence. ACK only after each contiguous event has been applied. Live WebSocket delivery can race the HTTP replay request, so clients must not apply replay and live frames independently.


### Durable runtime snapshots

A world owner or admin with an active session may request an on-demand snapshot:

`POST /api/v1/instances/{instanceID}/snapshots`

The snapshot is captured while holding the instance row lock, so entity/audio/terrain mutations that append durable events are ordered against its `through_sequence`. It contains active entities, current room audio (when initialized), and all terrain chunks for the world. Payloads are limited to 8 MiB; oversized worlds receive HTTP 413 and no partial snapshot is stored. The JSONB payload is SHA-256 checked on read.

A session may fetch the latest snapshot with:

`GET /api/v1/world-sessions/{sessionID}/snapshot`

When event replay returns `snapshot_required=true`, inspect `snapshot_available`. If true, fetch and verify the snapshot, replace the corresponding local durable state, then replay from `snapshot_through_sequence`. If false, hydrate authoritative entities, audio and terrain from their state APIs. Snapshots may be created manually by an owner/admin or automatically by the background scheduler. Only the newest three snapshots per instance are retained. Durable event history is not pruned.


### Automatic snapshot scheduling

InRealm runs a background snapshot scheduler on a single elected process. A PostgreSQL session advisory lock prevents multiple API replicas from scheduling the same work; non-leader replicas retry election so they can take over after the leader exits. The leader scans every five minutes and snapshots running instances after at least 250 new durable events since the latest checkpoint, processing at most 25 instances per pass. The threshold is rechecked under the instance row lock before capture. Oversized states (over 8 MiB) are skipped and logged; they are retried on a later pass. Only the newest three snapshots per instance are retained. This scheduler does not delete or truncate world_instance_events. A separate opt-in retention worker is available but disabled by default.


### Event-log retention and pruning

The backend can calculate a conservative per-instance candidate sequence for future event retention. The candidate is the minimum of: the latest persisted snapshot sequence, the lowest ACK among all unexpired active or suspended Viewer sessions, and the lowest cursor among every registered InRealm process dispatcher. The result is also capped at the instance high-water mark. Missing snapshots or dispatcher cursors produce a zero watermark. Expired sessions no longer block retention because they must recover from a stored snapshot or authoritative-state hydration when they enter again. Stale dispatcher cursor rows remain part of the minimum until startup cleanup verifies that their process advisory lock is no longer held; this can delay cleanup but cannot make deletion unsafe.

A retention worker is implemented but is disabled by default. Enable it only after the Viewer has shipped contiguous event application and ACK behavior. When enabled, one PostgreSQL advisory-lock leader scans every ten minutes in batches of 25. It first discovers instances with a non-empty safe prefix, then revalidates all barriers under the instance row lock before deleting events through the safe sequence. Snapshot creation and durable state mutations also lock the instance row, so the pruning decision is serialized with both. The worker never deletes snapshots, sessions or dispatcher cursors. It preserves the snapshot at the deleted prefix boundary; events after that sequence remain available for replay. Configure INREALM_RUNTIME_EVENT_RETENTION_ENABLED=true to opt in. The default is off.


### Snapshot fan-out benchmark

The unit benchmark `BenchmarkPresenceHubLocalSnapshotEventsAllBatched` measures in-memory snapshot event construction at 1,000 and 10,000 sessions, with allocation reporting and the production batch size of 128. Run it with:

```sh
go test ./internal/world -run '^$' -bench '^BenchmarkPresenceHubLocalSnapshotEventsAllBatched$' -benchmem
```

This isolates PresenceHub enumeration and event-copy costs. It does not measure PostgreSQL NOTIFY throughput, multi-node recovery latency, network contention or end-to-end memory under concurrent reconnects. Those require a separate controlled PostgreSQL load test; no capacity or recovery-time SLO is claimed from this microbenchmark.


### Opt-in PostgreSQL transient recovery load test

A real LISTEN-backend disconnect/reconnect test can measure high-cardinality peer rehydration without slowing the normal CI suite. Set `DATABASE_URL` and `INREALM_RUN_TRANSIENT_LOAD_TESTS=true`; optionally set `INREALM_TRANSIENT_LOAD_SESSIONS` (1–10,000, default 1,000), then run:

```sh
INREALM_RUN_TRANSIENT_LOAD_TESTS=true INREALM_TRANSIENT_LOAD_SESSIONS=1000 go test ./internal/world -run '^TestPostgresTransientFanoutHighCardinalityReconnect$' -count=1 -v
```

The test terminates the source node's actual PostgreSQL LISTEN backend, waits for its reconnect and local snapshot re-advertisement, and records recovered sessions, elapsed time, and database-wide NOTIFY queue usage before/after. It fails if any seeded presence/avatar pair is not restored within the test deadline. This is a controlled two-process transport test, not a production-cluster capacity SLO; run multiple session sizes and repetitions against a representative PostgreSQL deployment before choosing operational limits.
