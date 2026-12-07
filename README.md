# InRealm

**InRealm** is the independent backend and world-runtime foundation for the InRealm virtual-world platform.

It is intentionally separate from the Second Life viewer and from the reusable UVW technology layer. The viewer is a client/integration surface; InRealm owns its identity, world sessions, authoritative world state, persistence, permissions, and platform services.

## Project status

Early foundation. The first milestone is a small, runnable Go backend with explicit module boundaries and a health endpoint. The architecture is designed to begin as a modular monolith and allow selected modules to become independent services when scale and operational evidence justify it.

## Architectural boundaries

- **InRealm platform:** accounts, authorization, worlds, land/space ownership, sessions, presence, social, economy, creator and asset workflows.
- **World runtime:** authoritative simulation for a world instance, entities, interactions, physics integration, and state replication.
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

## Quick start

Requirements: Go 1.23 or newer.

```sh
go run ./cmd/inrealm
```

The server listens on `:8080` by default.

- `GET /healthz` — process health
- `GET /readyz` — readiness

Set `INREALM_HTTP_ADDR` to change the listen address.

## Documentation

- [Architecture](docs/ARCHITECTURE.md)
- [Development roadmap](docs/ROADMAP.md)
- [Architecture decisions](docs/decisions/0001-modular-monolith.md)

## Non-goals for the first milestone

- A production multi-region world cluster
- Full physics implementation
- Economy, marketplace, or payment processing
- SL protocol/server emulation
- Kubernetes or premature microservice deployment
