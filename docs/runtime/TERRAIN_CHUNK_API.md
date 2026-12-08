# InRealm Terrain Chunk API

**Status:** First persistent terrain-chunk slice, under review  
**Coordinate system:** World/scene-local XYZ in metres; chunk addressing uses signed XY tile coordinates.

## Endpoints

- `GET /api/v1/worlds/{worldID}/terrain/chunks/{chunkX}/{chunkY}`
- `PUT /api/v1/worlds/{worldID}/terrain/chunks/{chunkX}/{chunkY}`

Reads follow world visibility and membership rules. Writes are limited to the world owner, admins, and editors of active worlds. The authenticated principal is taken from the server-side identity context; the request cannot nominate an owner or editor.

## Chunk payload

A chunk is a regular square heightfield. Samples are row-major, with `samples_per_side * samples_per_side` finite elevations. The supported side length is 2 through 129 samples. `sample_spacing * (samples_per_side - 1)` must equal `chunk_world_size` within a small numeric tolerance.

Negative elevations are valid. The backend persists terrain elevation only. It does not persist a separate ocean depth or water `max_depth`; water depth is derived by the Viewer from the water surface and the shared terrain query.

## Versioning

- Create a new chunk with `expected_version: 0`.
- Update an existing chunk with its current server `version`.
- Successful writes increment the version.
- A stale write receives HTTP 409 (`terrain_version_conflict`) and must reload the chunk before retrying.

This prevents two editors from silently overwriting each other's terrain changes.

## Persistence and next integration

The first implementation stores elevations as JSONB in PostgreSQL and applies migration `015_world_terrain_chunks.sql`. The Viewer-side heightfield provider can consume the returned dimensions, spacing, elevations and version. A subsequent integration slice must connect scene package/chunk transfer to this API, feed the data into `HeightfieldTerrainProvider`, and propagate version changes to collision and water-depth caches.

This API does not yet implement chunk streaming, AOI subscription, binary compression, terrain sculpting commands, or WebSocket delta replication.
