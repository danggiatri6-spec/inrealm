# InRealm

**InRealm** is the independent backend and world-runtime foundation for the InRealm virtual-world platform.

It is intentionally separate from the Second Life viewer and from the reusable UVW technology layer. The viewer is a client/integration surface; InRealm owns identity, world sessions, authoritative world state, persistence, permissions and platform services.

## Project status

Early backend foundation. The repository now contains a Go HTTP process, health/readiness endpoints, PostgreSQL connection and embedded migration support, and the first identity/world-catalog schema. Domain APIs and production authentication are not implemented yet.

The architecture starts as a modular monolith and allows selected modules to become independent services when scale and operational evidence justify it.

## Architectural boundaries

- **InRealm platform:** accounts, authorization, worlds, land/space ownership, sessions, presence, social, economy, creator and asset workflows.
- **World runtime:** authoritative simulation for a world instance, entities, interactions, physics integration and state replication.
- **Viewer/client:** renders and sends user intent; it does not own authoritative shared-world state.
- **UVW:** reusable engine/runtime technology. InRealm may consume UVW interfaces, but platform policy and business rules do not belong in UVW.
- **Second Life compatibility:** an adapter boundary, not a dependency of the InRealm backend.

## Development principles

1. Server-authoritative shared state.
2. World and instance isolation.
3. Explicit permissions and ownership.
4. Versioned APIs and protocol messages.
5. Persistence separated from transient realtime state.
6. Interest management: replicate only relevant entities to each client.
7. Modular monolith first; split services only for a demonstrated reason.
8. No dependency on SL services for native InRealm operation.

## Local development

Requirements: Go 1.23+, Docker Compose.

Start PostgreSQL:

```sh
docker compose up -d postgres
```

PowerShell:

```powershell
$env:DATABASE_URL = "postgres://inrealm:inrealm-local@localhost:5432/inrealm?sslmode=disable"
go run ./cmd/inrealm
```

Bash:

```sh
export DATABASE_URL='postgres://inrealm:inrealm-local@localhost:5432/inrealm?sslmode=disable'
go run ./cmd/inrealm
```

The server listens on `:8080` by default. Set `INREALM_HTTP_ADDR` to change it.

- `GET /healthz` — process health; does not imply database readiness.
- `GET /readyz` — checks PostgreSQL connectivity. Returns HTTP 503 when `DATABASE_URL` is missing or the database is unavailable.

Migrations are embedded in the binary and applied at startup. The initial migration creates users, worlds, memberships and capability grants. Do not use the sample database password outside local development.

## Documentation

- [Architecture](docs/ARCHITECTURE.md)
- [Development roadmap](docs/ROADMAP.md)
- [ADR 0001: Modular monolith](docs/decisions/0001-modular-monolith.md)
- [ADR 0002: PostgreSQL system of record](docs/decisions/0002-postgresql-system-of-record.md)

## Not implemented yet

- Production authentication, account verification and recovery
- Public identity/world management APIs
- Full authorization policy enforcement
- World simulation, physics and realtime replication
- Assets, economy, marketplace and payments
- Production deployment and multi-region operations
