# ADR 0003: Server-authoritative shared world runtime

- Status: Accepted for implementation planning
- Date: 2026-12-08

## Context
InRealm must be a native shared 3D world, not merely a scene catalog/download service. First release requires shared instances, server-validated free movement, multiplayer replication and persistent object editing.

## Decision
1. InRealm owns InRealm sessions, movement authority, entities, permissions and durable edits.
2. Viewer performs local prediction/presentation but sends intent and never owns final shared state.
3. Users entering the same world and room key resolve to one shared instance.
4. HTTPS/JSON handles control-plane lifecycle; authenticated versioned WebSocket carries movement, presence, entity commands and replication.
5. PostgreSQL is durable system of record. In-memory runtime first; Redis only when multi-process coordination requires it. Binary assets remain in object storage.
6. First movement controller is server-side kinematic using collision data pinned to immutable scene version.
7. Entity mutation, revision, idempotency and replication event commit atomically; broadcast after commit.
8. Verified SL identity is an external subject linked to stable InRealm user ID; transient SL IDs are not primary keys.
9. Initial purchase/payment remains in SL. Runtime must not depend on billing-provider events.

## Consequences
Movement, editing and multiplayer replication are release blockers. Viewer/backend must share coordinate, collision, movement and entity contracts. Restart, lease fencing, snapshot/delta resync and two-client tests are mandatory. Modular monolith first.
