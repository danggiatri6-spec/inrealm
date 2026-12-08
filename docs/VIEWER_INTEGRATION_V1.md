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

Relevant event types: presence.joined, presence.left, avatar.state, room.audio.state,
entity.created, entity.updated, entity.deleted, session.heartbeat.ack and command.rejected.

Entity events use the common envelope's `entity_id`, `revision` and `sequence`
fields. For create/update, `payload` is the complete Entity object. For delete,
`payload` contains the entity ID and resulting revision. Entity events have an empty
`session_id`; clients must not require a session ID to process them.

For audio synchronization, seek_ms is the cursor at updated_at. When playing=true, clients advance the cursor using server time. Volume is normalized to 0.0–1.0. The Viewer fetches/plays the HTTPS media URL directly; InRealm does not fetch, proxy or transcode it.

## 5. Persistent InRealm entities

Entities are scoped to a running world instance and are independent of SL
`LLViewerObject` instances.

- `GET /api/v1/instances/{instanceID}/entities` returns
  `{"items":[Entity,...]}` for the authenticated active session.
- `POST /api/v1/instances/{instanceID}/entities` creates an entity and returns
  `{"entity":Entity,"sequence":N}`.
- `PATCH /api/v1/instances/{instanceID}/entities/{entityID}` updates transform
  and/or components. The JSON body must include `base_revision`.
- `DELETE /api/v1/instances/{instanceID}/entities/{entityID}` deletes using
  `base_revision`. Clients may send it as a JSON body; clients whose HTTP stack
  cannot attach a DELETE body may use `?base_revision=N`.

For reconnect recovery, clients can replay durable Entity events with:

`GET /api/v1/instances/{instanceID}/entity-events?after=N&limit=100`

The endpoint requires an authenticated active session in the instance. `after` is an
exclusive per-instance event sequence cursor (default 0); `limit` defaults to 100
and is capped at 500. The response contains `events`, `next_after` and `has_more`.
Each replayed event uses the same envelope fields as the WebSocket Entity event,
including `world_instance_id`, an empty `session_id`, `sequence`, `entity_id`,
`revision` and `payload`. Continue paging with `after=next_after` until
`has_more=false`. Persist the last fully applied sequence only after the event
has been applied successfully. The event log is currently retained without an
automatic pruning policy; a future retention policy must expose a snapshot/reset
cursor before deleting older events.

An Entity contains `id`, `entity_type`, `transform` (position, quaternion rotation
and scale), `components` and `revision`. Update/delete operations use optimistic
revision checks and return HTTP 409 on a stale base revision. A conflict requires
reloading the authoritative entity before applying another edit.

The current Viewer entity convention uses `entity_type="primitive"` with
`components.primitive_shape` for primitives, or `entity_type="gltf_instance"`
with `components.asset_uri` for glTF instances. Optional
`components.material` contains `base_color`, `metallic_factor`,
`roughness_factor`, `alpha_mode`, `alpha_cutoff` and
`base_color_texture_uri`. Components remain a JSON object owned by InRealm;
SL object IDs are never used as Entity IDs.

## 6. Current implementation boundary

The two-client runtime currently provides shared instance entry, one-use ticket consumption, presence, entity persistence/broadcast and validated avatar presentation-state synchronization. The avatar-state endpoint validates sequence, coordinate/quaternion ranges and a bounded displacement envelope; it is not yet a collision-authoritative movement simulator. Server-side collision, jump/acceleration simulation, AOI and production reconnect/recovery remain separate acceptance gates. Do not treat the current state-sync message as proof that free-roam physics is complete.

## 7. Session checkpoint and reconnect

Before an orderly disconnect (and periodically while active), save the current movement state with:

`POST /api/v1/world-sessions/{sessionID}/checkpoint`

The authenticated session owner submits `position` (3 numbers), `rotation` (x/y/z/w quaternion), `velocity` (3 numbers) and `grounded`. The server bounds all values, normalizes the quaternion and persists the checkpoint only while the session lease is active and the instance is running. The response is `204 No Content`.

To reconnect after a transport interruption, call:

`POST /api/v1/world-sessions/{sessionID}/resume`

Resume retains the original session and instance, requires the same authenticated user and a still-valid lease, revokes any older unused WebSocket tickets, and returns a fresh single-use ticket plus the latest checkpoint (if one exists). Connect to the returned `realtime_path` using the new ticket. A session whose lease has expired, or one that has been left/revoked, cannot be revived; the Viewer must perform a new World Enter flow instead. Resume does not create a new session.

