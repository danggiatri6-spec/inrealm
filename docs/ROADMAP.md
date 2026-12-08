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
- [ ] Persisted subscription/entitlement plans, grant revocation/expiry and end-to-end API/runtime enforcement.
- [ ] World lifecycle transition policy and administrative audit trail.
- [ ] World ownership transfer workflow and audit trail.
- [ ] World invitations with scoped, expiring and revocable tokens.
- [ ] Capability vocabulary and policy versioning.

## M2 — Sessions and presence
- [x] First-party opaque session storage foundation: cryptographically random bearer token, SHA-256 digest at rest, expiry checks, revoked-session rejection and active-user check.
- [x] Connect OAuth authorization-code callback to first-party session issuance and expose authenticated session creation.
- [x] Logout/revocation endpoint.
- [x] Refresh-token rotation and replay detection; reuse revokes the token family and its access session.
- [x] Session listing, per-device revocation and revoke-other-sessions.
- [ ] Enter/leave world workflow.
- [ ] Presence leases and disconnect cleanup.
- [ ] World-instance membership and reconnect rules.

## M3 — Authoritative world runtime
- [ ] World-instance lifecycle.
- [ ] Entity identity and component/state model.
- [ ] Server-validated movement and interaction commands.
- [ ] Object create/edit/delete authorization.
- [ ] Durable entity persistence and recovery.
- [ ] Snapshot and delta resynchronization.
- [ ] Terrain chunk identity, versioning and durable persistence.
- [ ] Shared terrain elevation/query contract, including valid negative elevations for seabed and underground terrain.
- [ ] Water-body definitions with spatial boundaries and surface configuration; no independently configured water depth.
- [ ] Derived water depth from water surface elevation minus shared terrain elevation.
- [ ] Terrain-edit invalidation of collision, water-depth and render/query caches.
- [ ] Multi-client consistency tests for terrain versions, water-body membership and terrain edits.

## M4 — Realtime replication
- [ ] Versioned WebSocket protocol.
- [ ] Connection authentication and backpressure.
- [ ] Interest management by world, region and spatial cell.
- [ ] AOI subscription and entity visibility policy.
- [ ] Multi-client integration tests and load baselines.
- [ ] Replicate terrain chunk/version changes and water-body configuration changes; do not replicate per-frame water animation.
- [ ] Replicate avatar movement/water-state transitions needed for remote presentation.

## M5 — Assets and creator workflows
- [ ] Asset metadata, ownership and permissions.
- [ ] Object storage, upload validation and content hashing.
- [ ] Scene/package references and dependency validation.
- [ ] Creator-facing APIs.
- [ ] Terrain heightfield/material asset references and validated chunk upload/download.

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

## Terrain and water contract

The proposed cross-repository contract is documented in [Terrain and Water Runtime Contract](runtime/TERRAIN_WATER_RUNTIME_CONTRACT.md). It is a design baseline only; none of the unchecked runtime capabilities above should be treated as implemented until code, automated tests and an end-to-end multi-client validation exist.
