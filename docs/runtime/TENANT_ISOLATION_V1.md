# Tenant Isolation and Shared SL Land Anchors — v1

Status: implementation contract  
Date: 2026-12-08

## 1. Product rule

One Second Life parcel may act as the common entry/identity anchor for up to 25 independently rented InRealm worlds. The parcel is not the security boundary.

Second Life keeps its own Avatar visibility behavior. People on the same SL parcel may see one another according to SL's rules, including when they are far apart. InRealm must not attempt to repair, override, or rely on SL parcel privacy settings.

InRealm private-world content is governed only by InRealm authorization. Seeing an Avatar in SL does not grant access to that person's InRealm world, presence, activity, assets, or communications.

## 2. Security boundaries

- **Tenant boundary:** one independently rented InRealm world (\`world_id\`) and its owner-controlled membership/grants.
- **Runtime boundary:** one running room/session instance (\`world_instance_id\`) within a tenant world. Realtime presence, avatar state, room audio and scene events are scoped to this ID.
- **SL anchor:** a shared entry reference only. It is not an authorization principal, tenant ID, world ID, or permission grant.
- **Account identity:** the authenticated InRealm user linked to an SL identity. Client-supplied owner IDs, tenant IDs, roles or membership claims are never authoritative.

A tenant may run more than one room/instance inside its own world. Those instances do not automatically share realtime presence. A tenant must explicitly join the same instance to participate in that room.

## 3. Default-deny policy

1. New tenant worlds default to \`private\`.
2. Only the owner and explicitly authorized members/visitors may discover or enter a private world.
3. Cross-tenant invitations are explicit, scoped to one target world, revocable, and optionally time-limited. They do not grant access to the inviter's other worlds.
4. No cross-tenant visibility or data access is implied by shared SL parcel, region, coordinates, distance, account linkage, or common backend process.
5. Public visibility, where deliberately enabled, exposes only the explicitly published public surface. It must not expose private room state, member lists, presence, chat, inventory, or asset origins.

## 4. Required enforcement points

Every operation that accepts a world, instance, session, entity, chunk, package, audio object, invitation, or asset identifier must derive the caller from the authenticated server principal and verify the complete ownership chain. Never authorize solely because a caller knows a UUID.

- World catalog and metadata: verify world visibility or membership.
- Enter / resume / leave: verify the session owner, world membership/grant, package entitlement, lifecycle and active lease.
- Entity CRUD and snapshots: verify that the entity/instance belongs to the authorized world and session.
- Terrain: verify both world ownership and the requested chunk's world binding.
- Room audio: verify the active session and exact instance.
- WebSocket ticket: single-use, short-lived, and bound to user + session + world + exact instance.
- WebSocket frames and cross-node fan-out: route only by authenticated \`world_instance_id\`; ignore client-supplied identity fields.
- Scene packages and assets: do not expose private origin URLs in catalog responses. Use short-lived, scoped delivery grants before private bytes can be fetched.
- Cache keys: include tenant/world identity and, for runtime state, instance identity. Never key private data by SL parcel or spatial coordinates alone.
- Logs, metrics and admin tools: do not expose private content or presence to other tenants; privileged access must be separately authorized and audited.

Authorization must be checked on every request and on long-lived session renewal. Revoking a member, invitation, or entitlement must prevent further API use and heartbeat renewal; existing sockets must be disconnected or denied subsequent commands promptly.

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
- Presence, avatar, room-audio and scene/entity events from A never reach B.
- A private world is not listed, readable, enterable, or enumerable by an unrelated user.
- A session, entity, snapshot, terrain chunk, room-audio state or asset ID from A cannot be used to read or mutate B.
- Revocation blocks new entry and renewal and terminates or disables existing access.
- Two tenants using the same SL anchor remain isolated even when their avatars are simultaneously visible in SL.
- Random UUID guessing, modified client payloads and direct endpoint calls do not bypass these checks.

## 7. Current implementation status

The Runtime WebSocket ticket and fan-out paths already carry an exact \`world_instance_id\`, and the regression test in \`runtime_tenant_isolation_test.go\` verifies wrong-instance ticket rejection and no cross-instance scene-event delivery.

This is not a completed tenant-security certification. HTTP resource handlers, private asset delivery, cache boundaries, administrative access, invitation lifecycle and all cross-tenant data queries still require a systematic audit and targeted integration tests. Keep the implementation Draft until those gates pass.
