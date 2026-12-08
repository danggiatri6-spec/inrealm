# InRealm

**InRealm** is the independent backend and world-runtime foundation for the InRealm virtual-world platform.

It is intentionally separate from the Second Life viewer and from the reusable UVW technology layer. The viewer is a client/integration surface; InRealm owns identity, world sessions, authoritative world state, persistence, permissions and platform services.

## Project status

The Go backend includes PostgreSQL persistence and migrations, health/readiness endpoints, an authenticated World Catalog API, OIDC discovery and signed ID-token verification. A first-party opaque-session layer is now present: access and refresh tokens are generated with cryptographic randomness and only SHA-256 digests are stored. OIDC authorization-code login issues a 15-minute access session plus a 30-day opaque refresh token. Refresh tokens rotate atomically; reuse of a rotated token revokes its entire token family and access session. Clients must serialize refresh requests. Sessions are accepted by API authentication and logout revokes the access session and its refresh family. Identity linking supports multiple explicitly configured OIDC issuers through a server-side provider registry.

The scene package catalog stores versioned metadata and world-scoped visibility. Private manifest origins are withheld from catalog responses. Scene access is evaluated against owner status and explicit owner grants. Subscription-backed entitlements and plan mappings are a dormant future capability, not a payment integration. Initial purchases and payments remain inside Second Life; InRealm does not collect payments or integrate Stripe/Paddle. A future entitlement adapter requires a supported, verifiable SL-side purchase signal. The separate local-filesystem scene origin and trusted local ingestion CLI are implemented; the optional owner-authenticated upload-intake API streams opaque package archives into an isolated quarantine directory with a one-use session, per-world session cap, 600 MiB hard limit and SHA-256 receipt. This is intake only: quarantined bytes are not extracted, scanned, promoted or served.

The authenticated `POST /api/v1/worlds/{worldID}/scenes/{packageID}/download-grants` endpoint issues an Ed25519-signed capability for up to five minutes only after rechecking world visibility and current scene entitlement; the grant never outlives a time-limited entitlement. Its claims are bound to the user, world, immutable package version and manifest SHA-256. The response never includes the private origin URL and is marked `Cache-Control: no-store`. Configure `INREALM_SCENE_GRANT_SIGNING_KEY` with a base64-encoded 64-byte Ed25519 private key; generate a key pair with `go run ./cmd/scene-grant-keygen`, keep the private key only in InRealm, and provision the public key to the private delivery origin. The separate `cmd/scene-origin` process provides a local-filesystem byte-serving adapter. It verifies the Ed25519 grant, exact world/package/version binding, manifest digest, declared asset paths and asset digests before serving. It uses only the public key; the InRealm private key remains in the API service. The origin also requires `DATABASE_URL` and checks the persisted `jti` registry plus current world membership and scene entitlement on every manifest/asset request; registry/database failure is fail-closed (503). Configure the origin with a least-privilege read-only database role. Owner entitlement revocation and trusted subscription-state updates revoke outstanding grants transactionally. Signature-only origin validation is not supported. A production CDN/object-storage adapter, immutable deployment workflow and hardened open-beneath filesystem access remain pending. Do not forward InRealm access tokens to the delivery origin.

Verified subscription-event reconciliation and plan mapping mutations are serialized per world in PostgreSQL; provider event timestamps are normalized to database microsecond precision so stale or equal-time events cannot overwrite newer state. This is dormant entitlement infrastructure and does not accept payments.

The initial shared-runtime slice resolves users to one world/scene/room instance, issues single-use WebSocket tickets, maintains presence and validates/broadcasts avatar presentation state. Shared room audio has revisioned persistent state (audio_url, playing, seek_ms, volume) and is broadcast after commit. InRealm stores only the HTTPS media URL and playback cursor; the Viewer loads media directly. Avatar-state replication is a presentation synchronization layer, not yet collision-authoritative movement simulation. Persisted entity, room-audio and terrain events share `world_instance_events`; each InRealm process runs an independent durable dispatcher cursor and broadcasts committed events to its own local WebSocket clients. `INREALM_NODE_ID` may be set as a node identity prefix (otherwise hostname is used); the process always appends its PID and a cryptographically random boot ID, so a restart cannot inherit a stale dispatcher cursor even if the PID is reused. The dispatcher polls the durable log, so PostgreSQL notifications are not a delivery dependency. A process restart creates a new node identity and seeds its cursor at the current instance high-water mark; reconnecting Viewers must hydrate authoritative state rather than expect old transient notifications to be replayed. Sessions persist the highest contiguous durable event ACK and expose authenticated paginated event replay. If the retained log cannot cover the requested sequence, the Viewer rehydrates entities, room audio and terrain from their authoritative APIs; world owners/admins can create bounded on-demand snapshots containing entities, room audio and terrain; replay reports whether a snapshot can bridge a detected event-log gap. The writer keeps only the latest three snapshots per instance. A background snapshot scheduler now creates checkpoints every five minutes after 250 new events. A separate event-log retention worker is implemented but disabled by default (`INREALM_RUNTIME_EVENT_RETENTION_ENABLED=false`); when explicitly enabled it prunes only the prefix covered by the latest snapshot, every unexpired active/suspended Viewer ACK, and every registered process dispatcher cursor, rechecking under the instance row lock. Durable event history is therefore retained by default.

The architecture starts as a modular monolith and allows selected modules to become independent services when scale and operational evidence justify it.

## Local development

Requirements: Go 1.23+, Docker Compose.

One-command local startup (starts PostgreSQL, waits for readiness, then runs the API on loopback with local development-header authentication):

- Bash: ./scripts/dev-up.sh
- Windows PowerShell: ./scripts/dev-up.ps1

The cmd/inrealm source directory is launched with go run ./cmd/inrealm (or build a binary with go build -o inrealm ./cmd/inrealm); it is not itself an executable file.

Start PostgreSQL:

```sh
docker compose up -d postgres
```

PowerShell:

```powershell
$env:DATABASE_URL = "postgres://inrealm:inrealm-local@localhost:5432/inrealm?sslmode=disable"
$env:INREALM_DEV_AUTH = "true"
go run ./cmd/inrealm
```

Bash:

```sh
export DATABASE_URL='postgres://inrealm:inrealm-local@localhost:5432/inrealm?sslmode=disable'
export INREALM_DEV_AUTH=true
go run ./cmd/inrealm
```

For local API requests, provide a pre-existing users.id value in the X-InRealm-Dev-User-ID header. This development resolver trusts that header and is not authentication. Never enable it on a public or shared network. For production, configure both `INREALM_OIDC_ISSUER` (HTTPS issuer URL) and `INREALM_OIDC_CLIENT_ID`; current resource-server clients send the provider-signed ID token as `Authorization: Bearer <id_token>`. The backend discovers provider metadata and verifies signature, issuer, audience and expiry before resolving the `(issuer, subject)` identity. New accounts require a verified email; matching email addresses never merge accounts. To allow another provider, set `INREALM_OIDC_PROVIDERS` to a JSON array of `{ "key": "work", "issuer": "https://login.example.com", "client_id": "client", "client_secret": "secret", "redirect_url": "https://app.example.com/api/v1/auth/oidc/work/callback" }` entries. Client secret and redirect URL are required together to enable authorization-code login. The primary provider can use `INREALM_OIDC_CLIENT_SECRET` and `INREALM_OIDC_REDIRECT_URL`. Start login at `GET /api/v1/auth/oidc/{provider}/start`; the callback validates one-time state, nonce, PKCE, issuer, audience and signature before issuing a 15-minute access token and a 30-day refresh token. When any provider enables authorization-code login, configure `INREALM_OAUTH_STATE_ENCRYPTION_KEY` as standard base64 encoding of exactly 32 random bytes (for example, `openssl rand -base64 32`). The backend uses versioned AES-256-GCM envelopes for PKCE verifiers at rest and refuses to start the code flow without a valid key. Keep the key stable across restarts and all replicas; losing or rotating it invalidates in-flight login transactions. Migration 007 intentionally clears outstanding short-lived OAuth states before replacing the legacy plaintext column. Submit the refresh token to `POST /api/v1/auth/refresh` to rotate both tokens. Refresh tokens are single-use; replay revokes the token family, so clients must serialize refresh requests. `POST /api/v1/auth/logout` revokes the access session and its refresh-token family. `POST /api/v1/identity/links` accepts `{ "provider": "work", "id_token": "..." }`; provider keys are allowlisted server-side and the client cannot supply an issuer URL. The browser login flow returns an opaque first-party InRealm session token. Clients should use that session for API requests; provider ID tokens remain supported for direct resource-server integrations. For native Viewer login, also configure `INREALM_PUBLIC_BASE_URL` as the canonical HTTPS origin (and optional deployment path, with no query or fragment), plus `INREALM_DEVICE_CLIENT_ID` as the registered Viewer public-client identifier. When at least one OIDC provider has both `client_secret` and `redirect_url`, the server enables the RFC 8628 device flow: the Viewer calls `POST /api/v1/auth/device/code` with `client_id` as form data, opens the returned `verification_uri`, and polls `POST /api/v1/auth/device/token` using the RFC 8628 `grant_type`, `device_code` and `client_id` form parameters. The browser user enters `user_code` and signs in; the OIDC callback binds the grant to the verified account but never returns device tokens to the browser. Raw device/user codes are not persisted. The Viewer must honor the returned polling interval, increase it by five seconds after `slow_down`, keep the access token in memory, and store the rotating refresh token in the operating system secure credential store.

- POST /api/v1/auth/device/code — create a native Viewer device authorization (requires configured HTTPS public base URL and OIDC authorization-code login).
- GET/POST /api/v1/auth/device/verify/{provider} — browser user-code confirmation and OIDC approval; user codes are submitted in a form body, never in a URL.
- POST /api/v1/auth/device/token — poll a device grant and receive the one-time InRealm token pair after approval.
- POST /api/v1/auth/refresh — rotate a one-time refresh token and receive a new access/refresh pair.
- POST /api/v1/auth/logout — revoke the current access session and refresh-token family.
- GET /api/v1/auth/sessions — list active first-party sessions for the current account.
- DELETE /api/v1/auth/sessions/{sessionID} — revoke one owned session and its refresh-token family.
- POST /api/v1/auth/sessions/revoke-others — revoke every other device session while preserving the current one.
- GET /healthz — process health.
- GET /readyz — checks PostgreSQL connectivity.
- POST /api/v1/worlds — create a Resident or Commercial world; authenticated principal becomes owner. Visibility is a separate private/public/invite_only setting.
- GET /api/v1/worlds — list worlds visible to the authenticated user.
- GET /api/v1/worlds/{worldID} — read a visible world.
- PATCH /api/v1/worlds/{worldID} — owner-only update of name, description or lifecycle state.
- GET /api/v1/worlds/{worldID}/members — owner/admin member roster.
- POST /api/v1/worlds/{worldID}/members — owner/admin adds an existing active user with a non-owner role.
- DELETE /api/v1/worlds/{worldID}/members/{userID} — owner/admin removes a member; owner membership is protected.
- GET /api/v1/worlds/{worldID}/scenes — list published scene packages when the caller can view the world.
- POST /api/v1/worlds/{worldID}/scenes — world owner registers a scene package version, manifest SHA-256 and `world_access` or `entitlement` access policy.
- POST /api/v1/worlds/{worldID}/enter — enter a world and receive a single-use WebSocket ticket.
- GET /api/v1/instances/{instanceID}/audio-state — read shared room audio state.
- PUT /api/v1/instances/{instanceID}/audio-state — update room audio state (world owner/admin, optimistic revision check).
- POST /api/v1/worlds/{worldID}/scene-upload-sessions — create an owner-only one-use upload session (enabled only when `INREALM_SCENE_QUARANTINE_ROOT` is configured).
- PUT /api/v1/scene-upload-sessions/{sessionID}/content — stream one opaque archive into quarantine; returns byte count and SHA-256, not a published scene.
- GET /api/v1/worlds/{worldID}/scenes/{packageID}/access — evaluate the authenticated user's scene access.
- POST /api/v1/worlds/{worldID}/scenes/{packageID}/download-grants — issue a five-minute package-scoped signed download capability; does not serve bytes.
- POST /api/v1/worlds/{worldID}/scenes/{packageID}/entitlements — world owner grants administrative access.
- DELETE /api/v1/worlds/{worldID}/scenes/{packageID}/entitlements/{userID} — revoke owner-issued access.
- PUT /api/v1/worlds/{worldID}/plans/{planCode}/scene-packages — world owner replaces a plan's scene-package allowlist; active subscription grants are reconciled transactionally.
- PATCH /api/v1/worlds/{worldID}/scenes/{packageID} — world owner disables or republishes an immutable scene version; disabling hides it from the catalog but does not revoke already downloaded copies or external URLs.

Example create request:

```json
{
  "slug": "my-private-garden",
  "name": "My Private Garden",
  "description": "A personal place to live and invite friends.",
  "type": "resident",
  "visibility": "private"
}
```

Migrations are embedded in the binary and applied at startup. Do not use the sample database password outside local development.

## Architectural boundaries

- **InRealm platform:** accounts, authorization, worlds, land/space ownership, sessions, presence, social, economy, creator and asset workflows.
- **World runtime:** authoritative simulation for a world instance, entities, interactions, physics integration and state replication.
- **Viewer/client:** renders and sends user intent; it does not own authoritative shared-world state.
- **UVW:** reusable engine/runtime technology. InRealm may consume UVW interfaces, but platform policy and business rules do not belong in UVW.
- **Second Life compatibility:** an adapter boundary, not a dependency of the InRealm backend.

## Documentation

- [InRealm & UVW unified development technical constraints v1.0](docs/DEVELOPMENT_TECHNICAL_CONSTRAINTS_V1.md) — shared mandatory engineering baseline for both repositories.
- [Architecture](docs/ARCHITECTURE.md)
- [Product backend requirements (migrated from Viewer planning)](docs/PRODUCT_BACKEND_REQUIREMENTS.md)
- [Development roadmap](docs/ROADMAP.md)
- [Creator source projects, Save As and SL-first delivery](docs/CREATOR_SOURCE_PROJECTS_AND_SL_DELIVERY_V1.md)
- [Scene claim keys and customer Scene library](docs/api/SCENE_CLAIMS_V1.md)
- [Customer-owned Scene deployments and SL position resolution](docs/api/SCENE_DEPLOYMENTS_V1.md)
- [Private scene delivery v1 security contract](docs/SCENE_DELIVERY_V1.md)
- [Private scene origin filesystem adapter](docs/PRIVATE_SCENE_ORIGIN_V1.md)
- [Viewer HTTP/WebSocket integration protocol v1](docs/VIEWER_INTEGRATION_V1.md)
- [ADR 0001: Modular monolith](docs/decisions/0001-modular-monolith.md)
- [ADR 0002: PostgreSQL system of record](docs/decisions/0002-postgresql-system-of-record.md)

The Creator source-project API now supports authenticated project creation, listing, reading, immutable Save revisions and independent Save As snapshots. This is source-project persistence only; it does not yet provide the visual Creator editor, asset library, SL exporter or product delivery workflow.

## Not implemented yet

- Account recovery and identity unlinking
- Full authorization policy enforcement across every API/runtime operation, invitations and audit trail
- Optional SL-side purchase/entitlement verification adapter, only if a supported and verifiable SL-side transaction signal becomes available; no external payment processor is planned for the initial product
- Quarantine validation worker, archive traversal/bomb defenses, malware/content scanning, expired-file cleanup and explicit creator publishing UI
- Production object-storage/CDN deployment and hardened filesystem operations
- Full world simulation and AOI-scale realtime replication; the current runtime foundation includes shared instances, durable entity/audio/terrain events, per-process WebSocket dispatch, ACK/replay and bounded on-demand/automatic recovery snapshots
- Assets, economy and marketplace (payments remain in Second Life for the initial product)
- Production deployment and multi-region operations
