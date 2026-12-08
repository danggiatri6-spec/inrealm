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
- [x] First-party opaque session storage foundation: cryptographically random bearer token, SHA-256 digest at rest, expiry checks, revoked-session rejection and active-user check.
- [x] OAuth callback session issuance, logout/revocation, refresh rotation/replay detection and per-device session management.
- [ ] Enter/leave workflow resolving users by (world_id, room_key) to the same shared instance.
- [ ] Single-use, scoped WebSocket ticket and authenticated realtime connection.
- [ ] Presence leases, disconnect cleanup, reconnect and session resumption.
- [ ] Runtime ownership lease and epoch fencing.

## M3 — Authoritative movement and object editing (first-release critical path)
- [ ] Versioned scene collision artifact usable by both Viewer and server.
- [ ] Kinematic movement simulation, input sequence validation, speed/bounds/collision checks and authoritative correction.
- [ ] Entity identity, transform/component schema and capability checks.
- [ ] Create, transform preview/commit, property patch, delete and idempotent operation handling.
- [ ] Durable entity mutation + revision + event transaction; tombstones and audit.
- [ ] Checkpoints, snapshots, event replay and sleep/wake recovery.

## M4 — Realtime multiplayer replication (first-release critical path)
- [ ] Versioned WebSocket v1 protocol and strict message validation.
- [ ] Presence, authoritative movement state, entity events and snapshot/delta resync.
- [ ] Bounded queues, backpressure, reconnect and runtime-epoch resync.
- [ ] Spatial-cell AOI and permission-aware filtering.
- [ ] Two-or-more-client integration tests covering movement, editing, room audio, unauthorized commands, reconnect and restart.
- [x] Shared room-audio state read/write with revision checks, durable event sequence and WebSocket snapshot/broadcast; Viewer loads HTTPS media directly.

M2, M3 and M4 are one required first-release vertical slice. Do not defer one of the three core capabilities to a later product release.

## M5 — Assets and creator workflows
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
- [ ] Product catalog and commerce domain.
- [ ] Ledger-based transactions and audit trail.
- [ ] External payment integration after legal and operational review.

## M7 — Scale and operations
- [ ] Runtime placement, instance ownership and handoff/recovery.
- [ ] Horizontal gateway scaling and capacity planning.
- [ ] Backup, restore and disaster recovery.
- [ ] Production security review.

## Delivery rule

Do not mark interfaces as completed features. Each feature needs a working vertical slice, tests, operational behavior and updated documentation. Prefer one complete end-to-end flow over disconnected service stubs.
