# Tenant Isolation and Shared SL Land Anchors — v1

Status: implementation contract  
Date: 2026-12-08

## 1. Product rule

One Second Life parcel may act as the common entry/identity anchor for up to 25 independently rented InRealm worlds. The parcel is not the security boundary.

Second Life keeps its own Avatar visibility behavior. People on the same SL parcel may see one another according to SL's rules, including when they are far apart. InRealm must not attempt to repair, override, or rely on SL parcel privacy settings.

InRealm private-world content is governed only by InRealm authorization. Seeing an Avatar in SL does not grant access to that person's InRealm world, presence, activity, assets, or communications.

## 2. Security boundaries

- **Tenant boundary:** one independently rented InRealm world (`world_id`) and its owner-controlled membership/grants.
- **Runtime boundary:** one running room/session instance (`world_instance_id`) within a tenant world. Realtime presence, avatar state, room audio and scene events are scoped to this ID.
- **SL anchor:** a shared entry reference only. It is not an authorization principal, tenant ID, world ID, or permission grant.
- **Account identity:** the authenticated InRealm user linked to an SL identity. Client-supplied owner IDs, tenant IDs, roles or membership claims are never authoritative.

A tenant may run more than one room/instance inside its own world. Those instances do not automatically share realtime presence. A tenant must explicitly join the same instance to participate in that room.

## 3. Default-deny policy

1. New tenant worlds default to `private`.
2. Only the owner and explicitly authorized members/visitors may discover or enter a private world.
3. Cross-tenant invitations are explicit, scoped to one target world, revocable, and optionally time-limited. They do not grant access to the inviter's other worlds.
4. No cross-tenant visibility or data access is implied by shared SL parcel, region, coordinates, distance, account linkage, or common backend process.
5. Public visibility, where deliberately enabled, exposes only the explicitly published public surface. It must not expose private room state, member lists, presence, chat, inventory, or asset origins.

## 4. Required enforcement points

Every operation that accepts a world, instance, session, entity, chunk, package, audio object, invitation, or asset identifier must derive the caller from the authenticated server principal and verify the complete ownership chain. Never authorize solely because a caller knows a UUID.

- World catalog and metadata: verify world visibility or membership.
- Enter / resume / leave: verify the session owner, world membership/grant, package entitlement, lifecycle and active lease.
- Entity CRUD and snapshots: verify that the entity/instance belongs to the authorized world and session, including current scene-package entitlement on snapshot creation and retrieval.
- Terrain: verify both world ownership and the requested chunk's world binding.
- Room audio: verify the active session and exact instance.
- WebSocket ticket: single-use, short-lived, and bound to user + session + world + exact instance.
- WebSocket frames and cross-node fan-out: route only by authenticated `world_instance_id`; ignore client-supplied identity fields.
- Scene packages and assets: do not expose private origin URLs in catalog responses. Issue short-lived, scoped delivery grants only after current world and package authorization. Persist only the opaque `jti` in `scene_download_grants`; never persist bearer tokens. Private delivery origins must call `VerifySceneDownloadGrantWithRegistry` (or an equivalent online check) for every object request, verify the exact object belongs to the signed world/package/version/manifest, and fail closed if the registry is unavailable. Stateless signature verification alone is not sufficient for private assets.
- Cache keys: include tenant/world identity and, for runtime state, instance identity. Never key private data by SL parcel or spatial coordinates alone.
- Logs, metrics and admin tools: do not expose private content or presence to other tenants; privileged access must be separately authorized and audited.

Authorization must be rechecked on every HTTP read/write and on WebSocket heartbeat renewal. Revoking a member or scene-package entitlement must block further authorized reads/writes and prevent heartbeat renewal; the WebSocket handler closes the connection when renewal fails. There can be a bounded interval until the next heartbeat is processed, so deployments should keep the heartbeat interval short.

## 5. Realtime visibility matrix

| Viewer | SL Avatar on shared parcel | InRealm tenant A private room | InRealm tenant B private room |
|---|---|---|---|
| SL user A, not authorized for either tenant | SL-native visibility | Denied | Denied |
| Tenant A member | SL-native visibility | Allowed by A's membership/grant | Denied unless separately invited |
| Tenant B member | SL-native visibility | Denied unless separately invited | Allowed by B's membership/grant |
| Visitor invited by A only | SL-native visibility | Allowed within invitation scope | Denied |

The table separates SL social presence from InRealm private-world access. It does not promise that SL itself hides avatars or activity.

## 6. Regression and acceptance tests

At minimum, automated tests must prove:

- A WebSocket ticket for instance A cannot connect to instance B.
- Presence and private scene/entity events from A never reach B.
- A private world is not listed, readable, enterable, or enumerable by an unrelated user.
- A session, entity, snapshot, terrain chunk, room-audio state or asset ID from A cannot be used to read or mutate B.
- Revoking a scene-package entitlement blocks existing sessions from entity-list reads, room-audio reads, snapshot creation/retrieval, checkpoint writes, heartbeat renewal and resume.
- Two tenants using the same SL anchor remain isolated even when their avatars are simultaneously visible in SL.
- Random UUID guessing, modified client payloads and direct endpoint calls do not bypass these checks.

## 7. Current implementation status

The Runtime WebSocket ticket and fan-out paths are scoped to exact `world_instance_id`. Regression coverage verifies wrong-instance ticket rejection, no cross-instance scene-event delivery, private-world discovery/entry denial, and access denial after a scene entitlement is revoked for entity-list reads, room-audio reads, snapshot creation/retrieval and checkpoint writes. Session heartbeat renewal and resume already reject revoked package access.

The grant registry migration and online verifier are implemented and the `cmd/scene-origin` service now requires PostgreSQL-backed online verification for every manifest and asset request. Owner entitlement revocation and trusted subscription-state updates revoke outstanding grant IDs transactionally; the origin also rechecks current world visibility/membership, package publication and current entitlement. A registry/database outage fails closed with HTTP 503. Deployments must configure `DATABASE_URL` on the origin with least-privilege read-only access. This is an initial isolation slice, not a completed tenant-security certification. Terrain read policy, every HTTP resource handler, private asset delivery integration, cache boundaries, administrative access, invitation lifecycle, and cross-tenant data queries still require systematic audit and targeted integration tests. Keep the implementation Draft until those gates pass.

## Membership administration and invitation audit

- Direct membership management currently uses authenticated owner/admin authority; callers cannot supply or override the actor identity.
- Only the world owner may grant or remove the `admin` role. World admins may manage lower-privilege roles, but cannot promote another user to admin or remove an admin.
- The current API is direct membership assignment by an existing user UUID, not an invitation workflow. It does not yet provide expiring, single-use, revocable invitation credentials or an acceptance step bound to the intended recipient. Do not treat a shared SL parcel, a known user UUID, or possession of a world UUID as an invitation.
- A production invitation flow remains a separate security gate: opaque high-entropy token stored only as a hash; exact world and inviter scope; intended recipient binding; expiry; one-time atomic acceptance; revocation; rate limits; and audit events. Acceptance must re-check the inviter's authority and world state, and must never grant access to sibling worlds or instances.

## Automated regression coverage

The repository CI runs `go test -race ./...` against PostgreSQL 17, followed by
`go vet ./...` and `go build ./...`. The tenant-isolation regression suite
covers wrong-instance WebSocket tickets, cross-instance presence/entity-event
leakage, private-world discovery and entry denial, entitlement revocation for
existing sessions, cross-tenant terrain GET/PUT denial, and owner/admin membership
privilege boundaries. Passing this suite is an implementation regression gate,
not a security certification; the invitation lifecycle and remaining audit gates
above are still outstanding.
