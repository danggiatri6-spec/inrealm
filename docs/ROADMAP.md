# InRealm Backend Roadmap

A milestone is complete only when code, tests and documentation agree. Checked items are implemented in the repository; unchecked items are not represented as finished.

## M0 — Repository and service foundation
- [x] Establish independent InRealm repository.
- [x] Document platform/runtime boundaries.
- [x] Runnable Go HTTP process.
- [x] Health and database-readiness endpoints.
- [x] PostgreSQL connection and embedded migration runner.
- [x] Local PostgreSQL Docker Compose configuration.
- [ ] Verify CI run and runtime smoke test.

## M1 — Identity and world catalog
- [x] Initial PostgreSQL schema for users and external identity subjects.
- [x] World catalog schema and lifecycle constraints.
- [x] World membership roles.
- [x] Explicit resource-scoped capability grant table.
- [ ] Identity domain model and repository.
- [ ] Authentication provider integration and account linking.
- [ ] Authorization policy evaluation and tests.
- [ ] World catalog create/read/update APIs.
- [ ] Resident and Commercial capability profiles.
- [ ] API contract and PostgreSQL integration tests.

## M2 — Sessions and presence
- [ ] Create/revoke authenticated client sessions.
- [ ] Enter/leave world workflow.
- [ ] Presence leases and disconnect cleanup.
- [ ] World-instance membership.
- [ ] Reconnect and session resumption rules.

## M3 — Authoritative world runtime
- [ ] World instance lifecycle.
- [ ] Entity identity and component/state model.
- [ ] Server-validated movement commands.
- [ ] Object create/edit/delete authorization.
- [ ] Durable entity persistence and recovery.
- [ ] Snapshot and delta resynchronization.

## M4 — Realtime replication
- [ ] Versioned WebSocket protocol.
- [ ] Connection authentication and backpressure.
- [ ] Interest management by world/region/spatial cell.
- [ ] AOI subscription and entity visibility policy.
- [ ] Multi-client integration tests.
- [ ] Load and latency baselines.

## M5 — Assets and creator workflows
- [ ] Asset metadata, ownership and permissions.
- [ ] Object storage integration.
- [ ] Upload validation and content hashing.
- [ ] Scene/package references and dependency validation.
- [ ] Creator-facing APIs.

## M6 — Social and economy
- [ ] Friends, groups and invitations.
- [ ] Product/catalog and commerce domain.
- [ ] Ledger-based transaction model.
- [ ] Audit trail and dispute-safe transaction semantics.
- [ ] External payment integration only after legal and operational review.

## M7 — Scale and operations
- [ ] Runtime placement and instance ownership.
- [ ] Horizontal gateway scaling.
- [ ] Runtime handoff/recovery strategy.
- [ ] Capacity planning and load testing.
- [ ] Backup, restore and disaster recovery.
- [ ] Production security review.

## Delivery rule

Do not advance a milestone by adding interfaces alone. Each feature needs a working vertical slice, tests, operational behavior and updated docs. Prefer one complete end-to-end flow over many disconnected service stubs.
