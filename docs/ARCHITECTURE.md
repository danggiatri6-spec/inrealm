# InRealm Backend Architecture

**Status:** Initial architecture baseline  
**Architecture style:** Modular monolith, with explicit extraction seams  
**Primary implementation language:** Go

## 1. Purpose

InRealm is the native platform backend for a persistent, multi-user virtual world. It must operate independently of Second Life and must not require the SL viewer to be the authority for native InRealm worlds.

The backend has two broad responsibilities:

- Platform control plane: identity, access, world catalog, ownership, lifecycle, social and commercial rules.
- World data plane: live world instances, authoritative simulation state, interactions, presence and replication.

The first implementation keeps both in one deployable process while preserving package boundaries. Runtime separation can be introduced later without changing domain contracts.

## 2. System context

```text
                 +----------------------------+
                 |       Client Layer         |
                 | SL Hybrid Viewer / Native  |
                 | Viewer / Creator Tools     |
                 +-------------+--------------+
                               |
                    HTTPS / WebSocket
                               |
                 +-------------v--------------+
                 |       InRealm Backend      |
                 |                            |
                 | API + Realtime Gateways    |
                 | Identity / World / Session |
                 | Permission / Presence      |
                 | World Runtime / Assets     |
                 +-------------+--------------+
                               |
                 +-------------v--------------+
                 |      Data Infrastructure   |
                 | PostgreSQL / Redis / Blob   |
                 +----------------------------+

       UVW: reusable engine technology behind stable interfaces
       SL services: optional compatibility adapter, never required
```

## 3. Core design rules

### 3.1 Server authority

Clients send **intent**, not trusted final state. The server validates identity, permissions, ownership, rate limits and world rules before committing shared state.

Examples:
- Client sends movement input; runtime validates and advances authoritative position.
- Client requests object placement; permission and parcel rules are checked before creation.
- Client requests an object edit; server validates edit rights and persists the accepted change.
- Client reports a local visual prediction; it does not overwrite authoritative state.

### 3.2 World isolation

A world is a durable product-level space. A world instance is one running execution of that world. A region/scene is a spatial partition within an instance.

Initial domain identifiers:
- `world_id`: durable world identity
- `instance_id`: runtime execution identity
- `region_id`: spatial partition identity
- `entity_id`: entity identity within the platform
- `user_id`: platform identity
- `session_id`: authenticated client session

All state-changing commands must carry sufficient world/instance context. Cross-world operations must be explicit and authorized.

### 3.3 Persistence boundary

Separate:
- Durable data: accounts, world definitions, ownership, permissions, asset metadata, saved entities and audit records.
- Ephemeral data: live connections, presence leases, transient movement snapshots and interest subscriptions.

PostgreSQL is the initial durable system of record. Redis may be introduced for ephemeral coordination and cache workloads. Object storage holds binary assets. Redis is not the source of truth for durable ownership or saved world content.

### 3.4 Realtime and interest management

Realtime Gateway owns client connections and transport concerns. World Runtime owns simulation and the decision about which state changes are relevant to a client.

Replication should be scoped by:
1. world and instance membership;
2. region or spatial cell;
3. visibility/proximity and subscription rules;
4. permissions and entity visibility;
5. message type and update frequency.

Do not broadcast every entity update to every connected user.

### 3.5 Modular monolith first

Start with one deployable Go service. Keep domain packages independent of HTTP, WebSocket and storage implementations. Use interfaces at genuine boundaries, not abstractions for every function.

Do not introduce microservices, Kubernetes, Kafka or distributed transactions in the first milestone.

## 4. Logical modules

| Module | Owns | Must not own |
|---|---|---|
| Identity | Users, credentials integration, authentication identity | World simulation |
| Authorization | Roles, grants, policy evaluation | Transport sessions |
| World Catalog | World definitions, types, lifecycle metadata | Live entity ticks |
| Ownership | Resident/commercial entitlements and space ownership | Payment processor internals |
| Session | Authenticated client sessions and world entry/exit | Durable account identity |
| Presence | Online state and presence leases | Durable world ownership |
| World Runtime | Instances, entities, commands, simulation lifecycle | Account credentials |
| Replication | Snapshots, deltas, interest subscriptions | Durable business policy |
| Asset Catalog | Asset metadata, ownership, references | Binary object storage implementation |
| Persistence | Repositories and transaction boundaries | Domain policy decisions |
| Gateway | HTTP/WebSocket transport, validation and serialization | Business rules |

These are logical boundaries. They are not separate network services yet.

## 5. Resident and Commercial spaces

Both space types use the same World Runtime and entity model, but differ through policy and entitlements.

- **Resident:** receives a private living space based on a curated landscape/template. Primary actions include furnishing, personalizing within allowed limits, and inviting visitors. Full-terrain development is not implied.
- **Commercial:** receives broader scene and terrain authoring capabilities for businesses such as cities, shops, clubs and resorts, subject to platform policy and resource limits.

Do not encode these differences as separate physics engines or separate world formats. Express them through capabilities, quotas, templates and authorization policy.

## 6. Initial API shape

HTTP endpoints are versioned under `/api/v1`.

Initial control-plane examples (future milestones):
- `POST /api/v1/sessions`
- `DELETE /api/v1/sessions/{session_id}`
- `GET /api/v1/worlds`
- `GET /api/v1/worlds/{world_id}`
- `POST /api/v1/worlds/{world_id}/enter`

Realtime transport will use a versioned WebSocket endpoint. The message envelope must include protocol version, message ID, type, and relevant world/instance/session context. Exact schemas are to be specified before implementing world commands.

Do not expose internal Go structs directly as public protocol contracts.

## 7. Runtime command lifecycle

A state-changing operation follows this sequence:

1. Authenticate the connection/session.
2. Validate protocol version and message shape.
3. Resolve world and instance membership.
4. Authorize the requested action.
5. Validate domain constraints and rate limits.
6. Apply the command to authoritative runtime state.
7. Persist durable changes when required.
8. Publish accepted state changes to relevant subscribers.
9. Return an acknowledgement or structured error.

For durable operations, persistence and in-memory state must have a documented consistency strategy. Never acknowledge a durable edit before its required commit succeeds.

## 8. Failure and recovery

- A disconnected client must not leave permanent presence state; use leases/expiry.
- A runtime restart must recover durable world content from persistence.
- Transient movement need not be written to the database on every frame; define snapshot/checkpoint policy later.
- Commands should carry idempotency or sequence information where retries could duplicate effects.
- Runtime ownership must be explicit before running multiple instances for the same world.
- A client must be able to resynchronize from an authoritative snapshot after missed deltas.

## 9. Security baseline

- TLS at public ingress.
- Authentication and authorization on every state-changing operation.
- Server-side ownership and capability checks.
- Input size limits, rate limits and WebSocket backpressure.
- Strict asset upload validation and storage isolation.
- Audit records for ownership, permission, economy and administrative changes.
- Secrets supplied through environment or secret management, never committed.
- No trust in client-provided prices, balances, permissions or final transforms.

## 10. Observability

Structured logs should include request/trace ID and, when applicable, user, world, instance and session IDs. Avoid logging credentials or private message content.

Metrics to add with the corresponding runtime milestones:
- active sessions and connections;
- worlds and instances active;
- command acceptance/rejection and latency;
- replication fanout and bytes per client;
- tick duration and simulation backlog;
- persistence latency and failures;
- reconnect and resynchronization counts.

## 11. Technology choices

Initial defaults:
- Go for backend services and runtime orchestration.
- HTTP/JSON for initial control-plane APIs.
- WebSocket for realtime transport.
- PostgreSQL for durable relational data.
- Redis only when ephemeral coordination/cache is needed.
- S3-compatible object storage for binary assets.
- Docker for repeatable local and deployment environments.

These are implementation defaults, not irreversible commitments. Benchmark and validate before adding infrastructure.

## 12. Cross-repository boundaries

The backend/product requirements migrated from the SL Hybrid Viewer planning documents are now maintained in [Product Backend Requirements](PRODUCT_BACKEND_REQUIREMENTS.md).

- **InRealm** is the canonical home for product identity, world catalog, ownership, authorization, sessions, presence, social, economy, assets, moderation, authoritative world state and realtime protocol.
- **SL-Miniature-Viewer / sl-hybrid-viewer** own Viewer-side integration, SL compatibility, input routing, render filtering, Avatar presentation and client build concerns. They may consume InRealm APIs but must not become the source of truth for product data or world simulation.
- **UVW** owns reusable engine/runtime technology and stable technical interfaces. It must not absorb InRealm-specific pricing, account, subscription or entitlement policy.
- Cross-repository communication uses versioned API/protocol contracts. Do not copy backend domain logic into the Viewer or put Viewer-specific C++ implementation in this repository.

The backend requirements document is the canonical destination for product-level requirements formerly mixed into Viewer planning, including Resident/Commercial product rules, social/invitation flows, creator/asset policy, economy and compliance.

## 13. Authoritative world runtime contract

The normative v1 API, WebSocket messages, logical PostgreSQL schema, movement authority, entity editing semantics, AOI, recovery and first-release acceptance gates are defined in [World Runtime v1 Contract](contracts/WORLD_RUNTIME_V1.md).

The first release is not complete until all three shared-world capabilities work end-to-end:
- Server-validated free movement with client prediction and server correction.
- Multiple users in the same shared instance with presence and realtime avatar-state replication.
- Server-authorized object create/edit/delete, collaborative preview, durable commit and restore after reconnect/restart.

These are one integrated release slice, not independent future milestones. Scene authoring/upload and asset delivery proceed alongside runtime work because the runtime requires immutable scene versions and server-readable collision artifacts.

## 14. First milestone

The first milestone is deliberately small:
- repository structure and build conventions;
- runnable HTTP process;
- health and readiness endpoints;
- configuration from environment;
- automated tests and CI;
- documented domain/API boundaries.

No fake world simulation or placeholder economy should be presented as implemented functionality.
