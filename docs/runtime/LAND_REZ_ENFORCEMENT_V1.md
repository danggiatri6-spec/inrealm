# Land Linkset Rez Enforcement v1

Status: first transactional rez path implemented for legacy prim-only linksets. Modern-path trusted weight ingestion, delete/return and edits remain outstanding.

## Endpoint

`POST /api/v1/instances/{instanceID}/land-linksets`

The authenticated editor supplies the target region and 4m land cell, prim count, and runtime metadata. Owner identity is always taken from the authenticated principal. The server resolves the parcel from the authoritative cell allocation; clients cannot select a parcel ID or submit capacity/usage totals.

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
9. Publishes the event only after commit.

## Deliberate compatibility boundary

This first rez endpoint accepts only legacy prim-only linksets. Mesh, non-Prim physics, non-root Prim physics and normal/specular-map triggers are rejected because the project does not yet have a trusted modern SL weight import/calculation pipeline. Client-provided weights are not accepted as trusted evidence and are never used to bypass quota.

Group-deeded parcel accounting is also rejected until group membership/role evaluation is implemented. The first owner pool is the authenticated user's aggregate parcel area within the same region.

## Not yet implemented

- Linkset delete/return and quota release.
- Linkset transform/move between parcels with source + destination checks.
- Link/unlink, resize, physics-shape and material-trigger updates.
- Trusted modern Download/Physics/Server weight ingestion and fixtures.
- Group-deeded owner pools and parcel access/ban lists.
- Full object-to-linkset association with `world_entities`.
- Viewer build floater integration.

This endpoint is the first server-authoritative rez/quota vertical slice, not full SL Land Impact parity.
