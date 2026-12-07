# InRealm

**InRealm** is the independent backend and world-runtime foundation for the InRealm virtual-world platform.

It is intentionally separate from the Second Life viewer and from the reusable UVW technology layer. The viewer is a client/integration surface; InRealm owns identity, world sessions, authoritative world state, persistence, permissions and platform services.

## Project status

The Go backend now includes PostgreSQL persistence and migrations, health/readiness endpoints, and an initial authenticated World Catalog API. Production OIDC discovery and ID-token verification are available when configured; the included header resolver remains explicitly for isolated local development only.

The architecture starts as a modular monolith and allows selected modules to become independent services when scale and operational evidence justify it.

## Local development

Requirements: Go 1.23+, Docker Compose.

Start PostgreSQL:

```sh
docker compose up -d postgres
```

PowerShell:

```powershell
$env:DATABASE_URL = "postgres://inrealm:inrealm-local@localhost:5432/inrealm?sslmode=disable"
$env:INREALM_DEV_AUTH = "true"
go run ./cmd/inrealm
```

Bash:

```sh
export DATABASE_URL='postgres://inrealm:inrealm-local@localhost:5432/inrealm?sslmode=disable'
export INREALM_DEV_AUTH=true
go run ./cmd/inrealm
```

For local API requests, provide a pre-existing users.id value in the X-InRealm-Dev-User-ID header. This development resolver trusts that header and is not authentication. Never enable it on a public or shared network. For production, configure both `INREALM_OIDC_ISSUER` (HTTPS issuer URL) and `INREALM_OIDC_CLIENT_ID`; clients send the provider-signed ID token as `Authorization: Bearer <id_token>`. The backend discovers provider metadata and verifies signature, issuer, audience and expiry before resolving the `(issuer, subject)` identity. New accounts require a verified email; matching email addresses never merge accounts.

- GET /healthz — process health.
- GET /readyz — checks PostgreSQL connectivity.
- POST /api/v1/worlds — create a Resident or Commercial world; authenticated principal becomes owner. Visibility is a separate private/public/invite_only setting.
- GET /api/v1/worlds — list worlds visible to the authenticated user.
- GET /api/v1/worlds/{worldID} — read a visible world.
- PATCH /api/v1/worlds/{worldID} — owner-only update of name, description or lifecycle state.
- GET /api/v1/worlds/{worldID}/members — owner/admin member roster.
- POST /api/v1/worlds/{worldID}/members — owner/admin adds an existing active user with a non-owner role.
- DELETE /api/v1/worlds/{worldID}/members/{userID} — owner/admin removes a member; owner membership is protected.

Example create request:

```json
{
  "slug": "my-private-garden",
  "name": "My Private Garden",
  "description": "A personal place to live and invite friends.",
  "type": "resident",
  "visibility": "private"
}
```

Migrations are embedded in the binary and applied at startup. Do not use the sample database password outside local development.

## Architectural boundaries

- **InRealm platform:** accounts, authorization, worlds, land/space ownership, sessions, presence, social, economy, creator and asset workflows.
- **World runtime:** authoritative simulation for a world instance, entities, interactions, physics integration and state replication.
- **Viewer/client:** renders and sends user intent; it does not own authoritative shared-world state.
- **UVW:** reusable engine/runtime technology. InRealm may consume UVW interfaces, but platform policy and business rules do not belong in UVW.
- **Second Life compatibility:** an adapter boundary, not a dependency of the InRealm backend.

## Documentation

- [Architecture](docs/ARCHITECTURE.md)
- [Product backend requirements (migrated from Viewer planning)](docs/PRODUCT_BACKEND_REQUIREMENTS.md)
- [Development roadmap](docs/ROADMAP.md)
- [ADR 0001: Modular monolith](docs/decisions/0001-modular-monolith.md)
- [ADR 0002: PostgreSQL system of record](docs/decisions/0002-postgresql-system-of-record.md)

## Not implemented yet

- OAuth authorization-code login/callback, refresh-token/session lifecycle, logout/revocation and user-facing account linking
- Full authorization policy engine, invitations, audit trail and administrative workflows
- Resident/Commercial entitlement enforcement
- World runtime, simulation and realtime replication
- Assets, economy, marketplace and payments
- Production deployment and multi-region operations
