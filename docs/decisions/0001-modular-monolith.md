# ADR 0001: Start as a modular monolith

- **Status:** Accepted
- **Date:** 2026-12-07

## Context

InRealm needs independent backend ownership for identity, worlds, sessions, realtime state and persistence. The product and runtime model are still being validated. Deploying many services immediately would add network, deployment, observability and consistency costs before their boundaries are proven.

## Decision

Build the first backend as one Go deployable with explicit internal domain modules and dependency direction. Keep transport and infrastructure at the edges. Extract a module into a separate service only when scaling, fault isolation, team ownership or deployment cadence provides a concrete reason.

## Consequences

Positive:
- One local development and deployment path.
- Easier transactions during early domain discovery.
- Fewer operational components.
- Domain boundaries can be tested before network boundaries are introduced.

Trade-offs:
- The process is a shared failure domain initially.
- Module dependency rules must be enforced through code review and tests.
- Scaling a single hot module independently is not available until extraction.

## Constraints

- Domain packages must not import HTTP handlers.
- Domain policy must not depend on PostgreSQL or Redis clients.
- Cross-module operations use explicit interfaces or application services.
- No direct cross-module database writes.
