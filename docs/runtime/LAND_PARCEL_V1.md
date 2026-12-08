# Land Parcel Runtime Contract v1

**Status:** implementation baseline for InRealm land ownership and parcel permissions.
**Compatibility target:** Second Life parcel semantics, implemented as native InRealm data.

## 1. Core model

InRealm adopts the SL land model: a region is divided into fixed 4 m × 4 m land units, and each unit belongs to exactly one parcel. Parcel boundaries are therefore cell-aligned and may be irregular. A parcel is an ownership/permission object, not a terrain tile and not a scene package.

The initial region footprint is 256 m × 256 m (64 × 64 land units, 4,096 units). Region coordinates are signed, so worlds may extend in any horizontal direction. The model must not assume a single region per world.

Terrain remains continuous and independent. Terrain chunks may cross parcel boundaries; one parcel may cover cells from multiple terrain chunks. Terrain height, seabed elevation and water depth are never stored in parcel records.

## 2. Domain entities

- **Land region:** one 256 m × 256 m parcel-allocation grid, addressed by signed region X/Y.
- **Land unit:** one 4 m × 4 m cell in a region, addressed by cell X/Y in [0, 63].
- **Parcel:** a named, owned set of land units within one region. A parcel can be non-rectangular and may be split/merged by reassignment of cells.
- **Parcel owner:** an InRealm user or an InRealm group. An SL UUID is not an InRealm owner identity.
- **Parcel revision:** monotonic region-level revision used for atomic cell reassignment and conflict detection.

Every land unit in an initialized region belongs to exactly one parcel. The initial/default parcel owns all 4,096 units. Splitting creates a new parcel and moves selected cells atomically; merging moves cells into the destination parcel and can archive the empty source parcel.

## 3. SL-style parcel controls

The parcel policy surface is modeled after SL parcel controls, with server-side capability checks:

- public access, invite/access list and ban list;
- build/create-object permission;
- object entry and object return policy;
- script execution permission;
- terraform permission;
- fly, damage and push restrictions;
- landing point and landing/look-at direction;
- parcel name and description;
- sale/listing state and integer price in the platform's configured currency unit;
- owner/group ownership and group-deeded parcel support.

The first API slice must persist the ownership grid, parcel metadata, revision and core flags. Access/ban lists, group role evaluation, sale transaction, object accounting/return and enforcement in the movement/object runtime are subsequent vertical slices. A stored flag is not considered enforced until the relevant server command checks it.

## 4. Ownership and permissions

World ownership does not imply unrestricted editing of every parcel after parcel ownership/deeding is enabled. World owner/admin retains platform-level management authority; parcel owner/group receives parcel-scoped rights. A visitor's access is evaluated against world visibility, parcel public/invite/ban policy and any group membership policy.

The backend is authoritative. The Viewer can render parcel boundaries and show controls, but cannot decide land ownership, access, sale completion or edit authorization.

SL integration is an adapter only. Do not reuse SL region IDs, local IDs, agent IDs, estate permissions or Grid database state as InRealm primary keys.

## 5. Persistence and concurrency

- Land units use integer cell coordinates, not floating-point polygons.
- A cell can reference only one parcel in its own world and region.
- Parcel cell changes run in one PostgreSQL transaction.
- Every mutation supplies the expected region revision. Stale changes return HTTP 409 and do not partially move cells.
- A successful region mutation increments the revision once and emits one durable land event for later realtime replication.
- World/region/parcel ownership is derived from the authenticated principal and current database state, never request-supplied owner IDs without authorization.
- Terrain chunk revisions and land region revisions are independent.

## 6. Initial API shape

- `GET /api/v1/worlds/{worldID}/land/regions/{regionX}/{regionY}`: return region revision, parcel metadata and cell ownership map.
- `POST /api/v1/worlds/{worldID}/land/regions/{regionX}/{regionY}/parcels`: create a parcel and assign an initial cell set.
- `PATCH /api/v1/worlds/{worldID}/land/parcels/{parcelID}`: update parcel name, description and supported policy flags.
- `PUT /api/v1/worlds/{worldID}/land/regions/{regionX}/{regionY}/allocation`: atomically reassign cells using expected_revision.
- `POST /api/v1/worlds/{worldID}/land/parcels/{parcelID}/split` and `POST .../merge`: convenience operations over the same atomic allocation primitive.

The API must cap request size and cell count, reject duplicate/out-of-range cells, reject cross-region parcel assignment and prevent an allocation that leaves cells unowned.

## 7. Rendering and runtime integration

The Viewer receives a parcel allocation snapshot/delta and renders parcel boundaries/selection locally. Parcel borders are overlays, not terrain mesh seams. InRealm sends authoritative parcel metadata and revision; the Viewer does not infer ownership from terrain chunks.

Movement, object placement, object entry, scripts and terraform commands must call the same parcel policy service. AOI and land events are replicated to authorized clients; land cell maps are not broadcast globally when a region is not subscribed.

## 8. Explicit non-goals for this first slice

- No SL Grid connection or SL land database mirroring.
- No land sale settlement or payment processing; initial purchases remain within SL as previously decided.
- No claim that access lists, bans, group roles, object return, terraform enforcement or realtime Viewer overlays are implemented by the schema alone.
- No independent water depth, terrain ownership or terrain-chunk parcel binding.


## 9. Land Impact capacity semantics (SL-compatible)

Land Impact is budgeted at both parcel and region/owner-pool levels; it is not a fixed number per parcel.

- Each region stores its configured total `land_impact_capacity`. The schema default of 22,500 matches the current Mainland full-region capacity profile. It is not universal: private full regions, Homesteads and other region tiers must set their actual configured total capacity.
- Each region stores an `object_bonus` multiplier in the SL-supported range 1.000–10.000. It changes parcel-local capacity but never increases the region's total capacity.
- Parcel area is the count of its assigned 4m × 4m cells multiplied by 16 m².
- Base parcel capacity is proportional to area: region LI capacity × parcel area / 65,536 m². Apply the configured object bonus, then cap the parcel-local result at the region's total capacity. Use deterministic integer rounding compatible with SL-observed fixtures.
- Parcels belonging to the same owner in the same region share their regional owner pool. Group-deeded parcels share a group pool. Capacity cannot be shared across regions. The backend must calculate both the parcel-local allowance and the owner/group regional pool before accepting a rez.
- Region-wide used LI must never exceed region capacity, even if object bonus makes an individual parcel's displayed capacity larger than its proportional base.
- `used_land_impact` on a parcel is a transactional cache, not the source of truth. It must be reconciled against active linkset records. The future linkset accounting table is the authoritative per-object source.
- The object budget policy for selected/sat-upon objects must be modeled explicitly if exact SL vehicle/selection behavior is required; do not silently exempt them from region capacity.

The official SL guidance confirms proportional parcel capacity, same-owner/group sharing within a region, and that object bonus redistributes parcel allowance without increasing the region-wide cap. See https://lindenlab.freshdesk.com/support/solutions/articles/31000171180-managing-parcel-objects and https://community.secondlife.com/knowledgebase/english/managing-your-parcel-r49/.

This section defines the contract; it does not implement rez enforcement.


## 10. Authoritative linkset ledger

Migration `019_world_land_linksets.sql` adds `world_land_linksets`, the authoritative persistent record for each rezzed object linkset. It is keyed to the existing parcel and region; it is not a second object inventory or asset store.

- One row represents one linkset, with owner user or deeded group, Prim count, mesh/physics/material LI triggers, transform, state and revision.
- Known LI stores the profile/version and the three modern weights plus provenance and a 64-character input digest. Unknown modern weights remain explicitly unknown; they are never written as zero.
- A known legacy Prim-only record may omit modern weights. A known modern-path record requires all three weights and provenance.
- `object_payload` contains only InRealm runtime object metadata. It must not be used to copy/export SL private asset bytes.
- Active linksets are the source of truth. `world_land_parcels.used_land_impact` remains a repairable cache.
- Rez, delete/return, parcel move, link/unlink, resize, physics-shape and material-trigger changes must lock affected Region and Parcel rows in deterministic order, update linkset rows and parcel usage caches, and append the durable world event in one PostgreSQL transaction.
- A cross-parcel move must check both source and destination parcel/owner pools. It must never temporarily free capacity outside the transaction.
- Unknown modern-path LI fails closed for quota-consuming operations until trusted SL weights are supplied.
- The schema is persistence foundation only: it does not yet expose a Rez API or enforce quotas.

The next implementation slice is the transaction service and HTTP/runtime integration. It must calculate area from `world_land_cells`; no client-supplied area, capacity, owner identity or used-LI total is authoritative.
