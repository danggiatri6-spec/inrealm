# ADR 0002: PostgreSQL is the durable system of record

- **Status:** Accepted
- **Date:** 2026-12-07

## Context

InRealm needs durable identity, world catalog, membership and authorization records. These records must survive runtime restarts and must not depend on ephemeral presence/cache infrastructure.

## Decision

Use PostgreSQL as the initial durable system of record. Keep migrations in the repository and embed them into the backend binary so a deployment can apply the exact schema version shipped with that binary. Apply each migration and its ledger entry in one transaction.

UUIDs identify users, worlds and grants. JSONB is reserved for world settings whose shape may evolve; core relationships and authorization fields remain relational and constrained.

## Consequences

- Durable ownership and permissions are not stored only in Redis or client state.
- Schema changes are reviewed and versioned with code.
- The first migration establishes users, worlds, memberships and explicit capability grants.
- Production migration execution must use a database role with schema-change permissions; the normal runtime role should be more restricted in a later deployment hardening milestone.
