# InRealm Terrain and Water Data Contract

**Contract ID:** INREALM-TERRAIN-WATER-001  
**Version:** 1.0-draft  
**Status:** Draft for backend/Viewer implementation review  
**Date:** 2026-12-10

## 1. Scope

This contract defines independent multi-layer Terrain and Water data for InRealm Scenes. It extends the original InRealm Go/PostgreSQL backend and World Runtime; it does not introduce a separate service or protocol.

## 2. Layer model

A Scene may contain multiple Terrain layers. Each layer is independently editable and stores:

- `layer_id`: stable identifier within the Scene.
- `name`: display name.
- `reference_elevation_m`: horizontal reference plane in Scene world coordinates.
- `min_height_offset_m`: minimum editable height relative to the reference plane.
- `max_height_offset_m`: maximum editable height relative to the reference plane.
- `terrain_version`: monotonic version for the layer/chunk data.
- `chunk_layout`: samples per side, world size and sample spacing.

Example only: a layer may use reference elevation 200 m, minimum offset -30 m and maximum offset +80 m. These are configurable values, not global constants.

Each layer is independent. Editing one layer must not silently alter another layer's reference elevation, terrain samples or water settings.

## 3. Terrain height semantics

A terrain sample's world elevation is:

`world_elevation_m = reference_elevation_m + height_offset_m`

The backend validates every sample against that layer's configured minimum and maximum offsets.

Terrain remains the authoritative geometric surface for water visibility and derived water depth.

## 4. Water model

A Terrain layer may define its own water configuration:

- `water_config_version`
- `surface_elevation_m`
- `water_bodies[]` (optional explicit extents/classification)
- render/material parameters, limited to safe validated values.

Water visibility is derived per sample/fragment:
- If terrain elevation is lower than the water surface, water may be visible, subject to the water-body extent/mask.
- If terrain elevation is equal to or higher than the water surface, that location is dry.
- Derived water depth is `max(0, surface_elevation_m - terrain_elevation_m)`.

Water configuration is independent per Terrain layer. A water surface on one layer must not implicitly affect another layer.

## 5. Water classification

The world supports freely combined land and water.

- **River:** inland flowing-water feature within land boundaries.
- **Lake:** inland standing-water feature enclosed by land boundaries.
- **Ocean:** water surrounding land boundaries.

Classification is explicit in persisted water-body metadata where authoring provides it. Where classification is derived from topology, the backend/authoring pipeline must record the resulting classification deterministically so the Viewer does not independently guess from incomplete local geometry.

The Viewer may use different material/rendering treatment for rivers, lakes and ocean, but must consume the same authoritative water-body identity and version.

## 6. Persistence and APIs

PostgreSQL remains the durable source of truth.

The backend implementation must extend the existing InRealm terrain chunk and World Runtime architecture. Exact route names and JSON envelopes must be reconciled with existing API conventions before implementation; this draft does not authorize a parallel API family.

Required operations:
- Read Scene Terrain layer metadata.
- Create/update/delete a layer subject to world ownership/editor permissions.
- Read/write versioned terrain chunks with optimistic concurrency.
- Read/update per-layer water surface configuration.
- Read/update explicit river/lake/ocean water-body extents and classification.
- Return authoritative versions for cache validation.

All writes require authenticated membership, edit capability, resource limits, schema validation and optimistic concurrency.

## 7. Realtime synchronization

- Persist a successful Terrain/Water change before publishing an event.
- Extend the existing durable World Runtime event sequence and protocol envelope.
- Events identify Scene/instance, layer, affected chunk or water configuration, and authoritative version.
- Prefer bounded invalidation events followed by authenticated fetch-by-version for large heightfields.
- Reconnect, replay and snapshot recovery must restore the latest committed Terrain and Water state.
- Terrain updates invalidate dependent water depth/visibility caches for affected chunks.

## 8. Validation and security

- Reject non-finite elevations, invalid ranges and out-of-bounds samples.
- Reject unknown layer IDs and stale expected versions.
- Bound chunk sizes, body counts and geometry payload sizes.
- Validate polygon/ring topology and prevent path or resource references from escaping the Scene package.
- Enforce owner/editor permissions on every mutation.
- Never accept Viewer-supplied derived depth as authoritative state.

## 9. Acceptance

- Multiple independent layers can be created and edited.
- Each layer has its own reference elevation and vertical range.
- Each layer has independent water elevation/configuration.
- Terrain above water is dry; terrain below water may display water.
- Inland rivers/lakes and surrounding ocean are represented distinctly.
- Terrain and Water updates persist and replicate through the existing durable event system.
- Reconnect/replay restores authoritative state and versioned Viewer caches converge.

---
**End of draft contract**
