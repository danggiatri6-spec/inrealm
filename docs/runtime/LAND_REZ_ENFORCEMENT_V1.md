# Land Linkset Rez Enforcement v1

Status: first transactional rez path implemented for legacy prim-only linksets. Modern-path trusted weight ingestion, delete/return and edits remain outstanding.

## Endpoint

`POST /api/v1/instances/{instanceID}/land-linksets`

The authenticated editor supplies the target region and 4m land cell, prim count, runtime metadata and optional transform. The server creates both a Viewer-visible `world_entities` primitive and its authoritative `world_land_linksets` accounting row in one transaction. The linkset row references the entity through migration 020. Owner identity is always taken from the authenticated principal. The server resolves the parcel from the authoritative cell allocation; clients cannot select a parcel ID or submit capacity/usage totals.

## Atomic transaction

The service:
1. Requires a running instance and an active, unexpired owner/admin/editor session.
2. Initializes the region through the existing authoritative region bootstrap if needed.
3. Locks the region and target parcel in a deterministic order.
4. Checks `allow_build` and resolves the parcel from the target cell.
5. Calculates legacy prim-only LI with the versioned SL profile.
6. Calculates parcel capacity, same-user regional owner-pool capacity and region capacity from database-owned cells and settings.
7. Fails closed if any active linkset in the region has unknown LI.
8. Inserts the authoritative linkset ledger row, updates the parcel usage cache and appends `land.linkset.rezzed` in the same transaction.
9. Appends both `entity.created` and `land.linkset.rezzed` durable events, then publishes them only after commit.

## Linkset deletion and quota release

`DELETE /api/v1/instances/{instanceID}/land-linksets/{linksetID}` requires a positive base revision. It locks the instance, region, parcel and linkset, marks the ledger row and linked runtime entity deleted, recomputes the parcel usage cache from remaining known active linksets and appends `entity.deleted` plus `land.linkset.deleted` atomically. A stale revision returns HTTP 409. The operation releases the deleted linkset's known LI for subsequent rez operations. If other active linksets in the parcel have unknown LI, deletion is blocked rather than publishing an incomplete parcel usage cache.

## Deliberate compatibility boundary

This first rez endpoint accepts only legacy prim-only linksets. Mesh, non-Prim physics, non-root Prim physics and normal/specular-map triggers are rejected because the project does not yet have a trusted modern SL weight import/calculation pipeline. Client-provided weights are not accepted as trusted evidence and are never used to bypass quota.

Group-deeded parcel accounting is also rejected until group membership/role evaluation is implemented. The first owner pool is the authenticated user's aggregate parcel area within the same region.

## Not yet implemented

- Object return policy and automatic return workflows (explicit linkset deletion is implemented).
- Linkset transform/move between parcels with source + destination checks.
- Link/unlink, resize, physics-shape and material-trigger updates.
- Trusted modern Download/Physics/Server weight ingestion and fixtures.
- Group-deeded owner pools and parcel access/ban lists.
- Generic `world_entities` update/delete is blocked for linked land entities so those mutations cannot bypass quota accounting; quota-aware resize/move/edit operations are still pending.
- Viewer build floater integration.

This endpoint is the first server-authoritative rez/quota vertical slice, not full SL Land Impact parity.
