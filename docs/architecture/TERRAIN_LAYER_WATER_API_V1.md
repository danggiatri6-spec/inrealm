# Terrain Layer and Water API Contract v1

Status: implementation contract for the InRealm Go/PostgreSQL backend.
This contract extends the existing terrain API without removing or changing the
legacy single-layer endpoints.

## Authority and compatibility

- PostgreSQL and the original InRealm Go modular monolith remain authoritative.
- The existing `/api/v1/worlds/{worldID}/terrain/chunks/{chunkX}/{chunkY}`
  endpoints remain supported during migration and address the default Ground layer.
- A legacy chunk write is mirrored to the default layer in the same database
  transaction. It must never update every layer.
- Legacy and layer-aware chunk versions are independent. The default-layer row
  stores a `legacy_source_version` watermark. A legacy write may advance the
  mirror only while the Layer version still equals the last mirrored legacy
  version; if a layer-aware edit has advanced it, the legacy write returns 409
  and rolls back both representations rather than overwriting newer data.
- A successful legacy write emits both the legacy chunk invalidation and the
  default-layer `terrain.layer.chunk.updated` invalidation in the same
  transaction. WebSocket publication occurs only after commit.
- Layer-aware APIs are the only way to read or mutate non-default layers.
- Every mutation is tenant-authorized by the existing World membership policy.
  Do not trust a client-supplied owner or actor ID.
- Terrain and water mutations increment durable versions and write runtime
  invalidation events in the same transaction as the data mutation.

## Coordinate and elevation model

Each World contains one or more independently configured terrain layers.
A layer stores:

- `reference_elevation_m`: the layer's world-space reference plane.
- `min_height_offset_m` and `max_height_offset_m`: the editable range relative
  to that reference plane.
- `version`: monotonically increasing layer configuration version.

For a terrain sample:

`world_elevation_m = reference_elevation_m + height_offset_m`

For example, a layer with reference elevation 200 m and offsets -30 m to +80 m
has an editable world elevation range of 170 m to 280 m. Other layers have
independent reference planes and ranges.

Each layer has one water surface elevation in world-space metres. For a sample,
`water_depth_m = max(0, water_surface_elevation_m - world_elevation_m)`.
A sample at or above the water surface is dry; a sample below it is wet.
Changing a layer's reference elevation does not silently rewrite its offsets.

## HTTP resources

All routes require the existing authenticated API middleware and return
`Cache-Control: private, no-store`. JSON decoders reject unknown fields and
oversized bodies. World and layer IDs are UUIDs.

### Terrain layers

- `GET /api/v1/worlds/{worldID}/terrain/layers`
  - Returns `{ "items": [Layer...] }` ordered by creation time and ID.
- `POST /api/v1/worlds/{worldID}/terrain/layers`
  - Creates a layer with name, reference elevation, and min/max offsets.
  - A World always has a default Ground layer; clients cannot delete it.
- `PATCH /api/v1/worlds/{worldID}/terrain/layers/{layerID}`
  - Updates layer metadata and elevation configuration.
  - Requires the expected layer version; stale writes return HTTP 409.

### Layer terrain chunks

- `GET /api/v1/worlds/{worldID}/terrain/layers/{layerID}/chunks/{chunkX}/{chunkY}`
- `PUT /api/v1/worlds/{worldID}/terrain/layers/{layerID}/chunks/{chunkX}/{chunkY}`

Chunk payloads use `height_offsets`, not absolute elevations. The server
validates sample count, spacing, finite values, layer range, world/layer
ownership, and expected chunk version. A write increments the chunk version.
Layer ID is part of the storage key, so equal chunk coordinates on different
layers never overwrite one another.

### Per-layer water surface

- `GET /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water`
- `PUT /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water`

The resource contains `surface_elevation_m` and
`water_config_version`. The surface elevation is in world-space metres and is
independent for each layer. A successful update increments the water config
version and invalidates water/terrain-derived render caches for that layer.

### Water bodies

- `GET /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water-bodies`
- `POST /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water-bodies`
- `PATCH /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water-bodies/{bodyID}`
- `DELETE /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water-bodies/{bodyID}`

Water bodies are Scene-local geometry and are classified as `river`,
`lake`, or `ocean`. Rivers and lakes represent inland water; ocean geometry
represents water surrounding/coastally adjacent to the landmass. The API stores
the explicit classification and geometry; the Viewer selects the corresponding
SL-compatible water rendering treatment. Do not infer that all water is ocean
or that every water polygon is an inland lake.

## Runtime invalidation events

Durable events are written in the same PostgreSQL transaction as each mutation:

- `terrain.layer.created`
- `terrain.layer.updated`
- `terrain.layer.chunk.updated`
- `terrain.layer.water.updated`
- `terrain.layer.water_body.created`
- `terrain.layer.water_body.updated`
- `terrain.layer.water_body.deleted`
- `terrain.layer.deleted`

Events carry World ID, layer ID, resource identity, and the new resource
version. Chunk samples and geometry are fetched through authenticated APIs;
events are invalidation/refresh hints, not unbounded payload replication.
Clients discard stale cache entries and ignore events older than the cached
resource version. A missed event is recoverable by fetching the current
versioned resource.

Terrain Layer mutations are persisted for both running and sleeping runtime
instances. Only running instances receive an immediate WebSocket notification;
a sleeping instance keeps the durable event in its existing sequence and
replays it after wake/re-entry. Event retention must not prune beyond the last
checksum-valid snapshot, the minimum unexpired session acknowledgement, and
the minimum registered dispatcher cursor. This ensures a deletion made while
a room sleeps cannot be resurrected by its pre-sleep snapshot.

## Current implementation status

The first API implementation slice is intentionally narrower than the full
contract above:

- Implemented in Go: list/create/update Terrain Layers, with optimistic layer-version checks and a guard that rejects range changes which would exclude existing samples.
- Implemented in Go: GET/PUT layer-aware Terrain chunks with optimistic
  chunk-version checks and layer-specific height-offset range validation.
- Implemented in Go: GET/PUT per-layer Water Surface configuration with
  optimistic water-config version checks.
- Implemented in Go: River/Lake/Ocean Water Body list/create/update/delete.
  Rivers accept LineString/MultiLineString geometry; lakes and oceans accept
  Polygon/MultiPolygon geometry. Coordinates are finite, bounded, 2D Scene-local
  XY values. Polygon rings must be closed, non-zero-area and non-self-intersecting;
  holes and MultiPolygon components must satisfy non-overlap topology rules.
  Water Body listing uses UUID keyset pagination with a 4 MiB page geometry cap
  and a transactionally enforced 10,000-body per-layer quota.
- Implemented in migrations: one default water-surface row for every existing
  and newly created Terrain Layer.
- Implemented transactionally with durable runtime invalidation events:
  `terrain.layer.created`, `terrain.layer.chunk.updated`,
  `terrain.layer.water.updated`, and all three Water Body CRUD event types.
  Events are committed with the mutation and published only after commit.
- Still pending: the Viewer data client and native Terrain/Water adapters.

## Compatibility and acceptance gates

1. Existing legacy terrain GET/PUT behavior remains unchanged for callers.
2. Legacy PUT updates the default Ground layer atomically and only that layer,
   unless a newer layer-aware edit exists, in which case it returns 409 without
   changing either representation.
3. Two layers can store different samples at identical chunk coordinates.
4. Layer range validation uses offsets; world elevation includes the reference
   plane exactly once.
5. Each layer's water surface is independent; dry samples have zero depth.
6. Inland rivers/lakes and surrounding ocean retain explicit classifications.
7. Unauthorized tenants cannot read or mutate layer, chunk, water, or geometry
   resources.
8. Mutations persist a versioned runtime invalidation event transactionally.
9. SL environment, Avatar coordinates, and SL object rendering are outside this
   API and remain unchanged.
