# InRealm Backend Roadmap

A milestone is complete only when implementation, tests and documentation agree.

## M0 — Repository and service foundation
- [x] Independent Go backend repository and documented architecture boundaries.
- [x] HTTP process, health and PostgreSQL readiness endpoints.
- [x] PostgreSQL connection and embedded, transactional migration runner with advisory-lock serialization for concurrent startup.
- [x] Local PostgreSQL Docker Compose environment.
- [x] GitHub Actions validation: gofmt, race-enabled tests, PostgreSQL integration tests, go vet and build.
- [ ] Production smoke test and deployment configuration.

## M1 — Identity and world catalog
- [x] Initial PostgreSQL schema for users, external identity subjects, worlds, memberships and resource-scoped grants.
- [x] Separate Resident/Commercial world type from private/public/invite-only visibility with a forward migration.
- [x] World catalog create, list, read and owner-update API routes.
- [x] World member roster, add and remove API routes with owner/admin enforcement and protected owner membership.
- [x] Owner membership is created transactionally with each world.
- [x] Visibility rules: owners/members can see private worlds; active public worlds are discoverable.
- [x] Server derives world ownership from the authenticated principal, never request JSON.
- [x] Input validation and HTTP handler tests.
- [x] PostgreSQL integration tests for migrations, ownership and public/private visibility.
- [x] OpenAPI contract for health, world catalog and world member management routes.
- [x] External identity table and repository: verified-email registration, multiple linked providers, unique subject protection and no automatic email-based account merging.
- [x] OIDC discovery and signed ID-token verification: signature, issuer, audience and expiry validation through go-oidc; Bearer authentication resolves stable issuer/subject identities and creates accounts only with verified email.
- [x] OIDC startup configuration fails closed for incomplete settings, non-HTTPS issuers, missing database or simultaneous development-header authentication.
- [x] Authenticated identity-link API: verifies a second signed ID token from the configured OIDC issuer and links its subject only to the authenticated principal; no email-based merging.
- [x] Multi-issuer OIDC provider registry for identity linking: explicit server-side provider keys, HTTPS issuer allowlist, independent audience verification, no client-supplied issuer URL.
- [x] OAuth authorization-code login/callback with one-time State, OIDC Nonce, PKCE S256 and issuer/audience/signature validation.
- [x] OAuth callback provisions or resolves the external identity and issues a first-party opaque session; authenticated API routes accept either OIDC bearer tokens or InRealm sessions.
- [x] Authenticated first-party session logout/revocation endpoint.
- [x] Opaque refresh-token rotation with atomic one-time use, token-family replay detection and family-wide revocation.
- [x] First-party session listing, per-device revocation and revoke-other-sessions workflow.
- [ ] Account unlink and recovery.
- [x] Versioned Resident/Commercial capability profile evaluator with deny-by-default tests.
- [x] PostgreSQL authorization evaluator for membership roles, lifecycle, public visibility and resource-scoped grants; grants cannot exceed product capabilities or transfer ownership.
- [x] Persisted world subscriptions and per-scene entitlement grants with expiry, revocation and subscription-period checks.
- [x] One-time Scene claim-key redemption: store only key digests, atomically claim once, grant purchase entitlement and list the authenticated user's claimed Scenes. Key issuance remains an internal verified-order fulfillment boundary; payment checkout is not implemented.
- [x] Customer-owned Scene deployment records: connect a buyer-owned target World to a creator-owned immutable source Package, manage the deployment list, and resolve SL Grid/Region/XYZ to an isolated runtime room.
- [x] Deployment-aware runtime activation: create runtime sessions in the customer Target World while loading the creator Source Package; enforce a composite deployment/package/target binding.
- [x] Deployment-scoped visitor download grants: five-minute signed grants without requiring visitor purchase entitlements; online origin registry revalidates target visibility, deployment state and the deployment owner's source-package license.
- [x] Authenticated scene access-decision API and owner-issued grant/revoke APIs.
- [x] Generic transactional verified-event ledger foundation with event-ID idempotency, payload-reuse conflict detection, stale-event protection and atomic subscription/entitlement reconciliation (not connected to a payment provider).
- [ ] Optional Second Life purchase/entitlement verification adapter, only after a supported and verifiable SL-side transaction signal is identified. No external payment processor is planned for the initial product.
- [x] Server-controlled world plan-to-scene-package mapping with transactional reconciliation of active subscription grants.
- [x] Authenticated world-owner API for managing plan-to-package mappings.
- [x] Five-minute Ed25519-signed, package/version/digest-scoped scene download grant issuance and offline verification; access is rechecked when the grant is issued.
- [ ] Private CDN/object-storage origin adapter that verifies grants and serves only the exact authorized manifest/assets; byte delivery is not implemented yet.
- [x] Versioned scene package metadata catalog scoped to worlds, with authenticated visibility and owner-only publishing.
- [x] Owner-controlled scene package lifecycle: disable and republish immutable versions; disabled versions disappear from the catalog.
- [x] Manifest URL must be HTTPS and its SHA-256 must be supplied as catalog metadata.
- [ ] Verify remote manifest bytes at publish time and bind delivery to the published digest.
- [ ] World lifecycle transition policy and administrative audit trail.
- [ ] World ownership transfer workflow and audit trail.
- [ ] World invitations with scoped, expiring and revocable tokens.
- [ ] Capability vocabulary and policy versioning.

## M2 — Shared world entry and presence (first-release critical path)
- [x] Enter/leave workflow resolving users by (world_id, scene_package_id, room_key) to the same shared instance.
- [x] Single-use, instance-bound WebSocket ticket and authenticated realtime connection.
- [x] 90-second presence lease renewal, heartbeat acknowledgement and disconnect notification.
- [ ] Reconnect/resume after client process restart and durable session recovery.
- [ ] Runtime ownership lease and epoch fencing.

## M3 — Authoritative movement and object editing (first-release critical path)
- [ ] Versioned scene collision artifact usable by both Viewer and server.
- [ ] Kinematic movement simulation, collision checks and authoritative correction. Current avatar frames are bounded presentation-state sync only.
- [x] Entity identity, transform/component schema and active-session role checks.
- [x] Entity create, transform/property update and delete APIs with optimistic revisions.
- [x] Durable entity mutation, revision and event transaction.
- [ ] Idempotent operation IDs, audit trail, checkpoints and complete snapshot/event replay recovery.

## M4 — Realtime multiplayer replication (first-release critical path)
- [x] Versioned WebSocket v1 envelope, one-use ticket binding and bounded avatar frame validation.
- [x] Presence, avatar presentation-state and entity-event broadcast.
- [ ] Collision-authoritative movement replication, snapshot/delta resync and runtime-epoch recovery.
- [ ] Bounded queues, backpressure and reconnect recovery.
- [ ] Spatial-cell AOI and permission-aware filtering.
- [x] Two-client integration for shared instance entry, presence and room-audio state broadcast.
- [x] Shared room-audio state read/write with revision checks and WebSocket broadcast; Viewer loads HTTPS media directly.
- [ ] Full two-Viewer end-to-end acceptance for free-roam movement, object editing, reconnect and restart.

M2, M3 and M4 are one required first-release vertical slice. Do not defer one of the three core capabilities to a later product release.

## M5 — Assets and creator workflows
- [x] Authenticated Creator source-project API: create/list/read projects, append-only Save revisions, optimistic concurrency and independent Save As from an explicitly selected source revision.
- [ ] Creator visual editor and browser workflow for source projects.
- [ ] Creator asset library with stable asset IDs, immutable versions, ownership and permissions.
- [ ] SL-compatible static house/furniture build pipeline with documented material, physics, linkset and Land Impact validation.
- [ ] SL product packaging and authorized in-world delivery workflow.
- [ ] Asset metadata, ownership and permissions.
- [ ] Object storage, upload validation and content hashing.
- [x] Scene/package references and versioned catalog metadata.
- [x] Initial local private scene origin: signed grant validation, package/version binding and per-asset digest verification.
- [x] Trusted local scene-ingest CLI: strict v1 manifest validation, declared-file allowlist, SHA-256/size checks, symlink rejection and atomic immutable staging.
- [x] Initial owner-authenticated scene upload-session API: per-world active-session cap, one-hour expiry, bounded 600 MiB streaming to isolated quarantine, one-use session, atomic opaque file creation and SHA-256 receipt (intake only; not a complete creator workflow).
- [ ] Quarantine validation worker, archive traversal/bomb defenses, malware/content scanning, expired-file cleanup, explicit publish workflow and production object-storage/CDN adapter.
- [ ] Scene dependency graph validation and creator-facing upload/publishing UI.

## M6 — Social and economy
- [ ] Friends, groups and invitations.
- [ ] Product catalog, creator offers, order lifecycle and commerce domain.
- [ ] Payment-provider checkout/webhook integration and verified purchase fulfillment that issues Scene claim keys.
- [ ] Hybrid Viewer automatic activation/polling and cache promotion; SL Rezzer/pod ownership proof.
- [ ] Deployment subscriptions, authoritative InRealm Prim metering, invoices and usage snapshots.
- [ ] Ledger-based transactions and audit trail.
- [ ] External payment integration after legal and operational review.

## M7 — Scale and operations
- [ ] Runtime placement, instance ownership and handoff/recovery.
- [ ] Horizontal gateway scaling and capacity planning.
- [ ] Backup, restore and disaster recovery.
- [ ] Production security review.

## Delivery rule

Do not mark interfaces as completed features. Each feature needs a working vertical slice, tests, operational behavior and updated documentation. Prefer one complete end-to-end flow over disconnected service stubs.


## Terrain and water contract

- [x] Versioned PostgreSQL terrain-chunk persistence with authenticated GET/PUT, per-chunk optimistic versioning, owner/admin/editor write permissions and negative-elevation support.
- [ ] Viewer terrain-chunk streaming/cache and HeightfieldTerrainProvider integration.
- [ ] Shared water-surface rendering and depth derived from the same terrain query; no independent water-depth storage.

The proposed cross-repository contract is documented in [Terrain and Water Runtime Contract](runtime/TERRAIN_WATER_RUNTIME_CONTRACT.md). It defines one shared terrain elevation authority and derives water depth from surface elevation minus terrain elevation. It is a design baseline only; terrain chunk persistence, water rendering, swimming and multiplayer terrain replication remain unimplemented until their code and multi-client tests land.
