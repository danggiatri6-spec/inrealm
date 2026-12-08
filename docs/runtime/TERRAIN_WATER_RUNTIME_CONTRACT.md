# Terrain and Water Runtime Contract

**Status:** Proposed implementation contract  
**Scope:** InRealm backend domain contract; Viewer rendering and character-controller implementations live in the Viewer/UVW repositories.  
**Branch:** `feat/terrain-water-foundation`

## 1. Product decision

InRealm uses one world-space coordinate system and one terrain model for all solid surfaces, including ordinary land and the seabed.

The ocean is a continuous water surface over terrain. **Water depth is not a separately authored or persisted setting.** At a horizontal location, depth is derived from the water surface elevation and the terrain elevation beneath it:

`depth(x,y) = max(0, surface_z(x,y) - terrain_height(x,y))`

Changing seabed elevation therefore changes water depth automatically. No per-ocean `max_depth`, depth-layer stack, or duplicate seabed mesh is introduced.

This rule applies to oceans and other terrain-bottomed water bodies. Enclosed pools or authored water volumes may use explicit volume boundaries, but their bottom collision should still resolve against the shared scene collision/terrain model where applicable.

## 2. Coordinate and spatial model

- Use a single right-handed world coordinate frame per world instance; the engine adapter documents the axis convention. The product contract uses `x/y` for the horizontal plane and `z` for elevation.
- Negative elevations are valid terrain values and must not be clamped to zero.
- The default ocean surface elevation is world environment data, not a terrain property.
- A world may contain multiple spatial regions and stacked/overlapping authored spaces. A spatial region is not synonymous with an elevation band.
- A water body is selected by its horizontal/spatial boundary and vertical volume rules, not merely by testing whether an avatar's Z coordinate is below the global sea level.
- Multiple water bodies may coexist. Overlap resolution must be deterministic and documented by the runtime; do not silently merge their identities.

## 3. Responsibilities

### Terrain domain/runtime

Owns:
- terrain chunk identity and version;
- height samples or a referenced heightfield asset;
- terrain material/layer references;
- terrain edit authorization and durable edit commits;
- authoritative terrain collision/query data.

Land and seabed use the same terrain representation and editing pipeline. A terrain surface may carry a semantic/material classification such as `land`, `beach`, `seabed`, or `cave_floor`; this classification must not create a second height authority.

### Water-body domain/runtime

Owns:
- water-body identity and type (`ocean`, `lake`, `pool`, or future compatible types);
- boundary/volume definition;
- base surface elevation or surface model reference;
- visual/environment profile reference (material, wave profile, optical profile);
- current/environment parameters when authored.

It does **not** own seabed elevation or a configured maximum depth. For a terrain-bottomed body, the runtime obtains bottom elevation from the shared terrain query/collision source.

### Viewer/UVW runtime

Owns local presentation and responsive simulation:
- GPU wave displacement, normals, reflections, foam and water shading;
- depth-based color and light attenuation;
- local water-surface and terrain queries backed by synchronized world data;
- avatar water-contact classification and swimming/diving presentation;
- LOD, frustum/visibility culling and streaming.

The backend synchronizes durable configuration and authoritative edits, not per-frame wave animation.

### Movement/world simulation

Owns authoritative or server-validated movement rules according to the world-runtime authority model:
- ground contact and terrain collision;
- water-volume membership;
- wading/swimming/diving state transitions;
- underwater head/eye state where needed for gameplay/presentation;
- collision with seabed and underwater objects.

Rendering shaders must never be the authority for collision or water-volume membership.

## 4. Contract-level data shapes

These are domain concepts, not a commitment to expose Go structs directly over HTTP or WebSocket.

```text
TerrainChunk
  world_id
  region_id
  chunk_id
  coordinate / bounds
  height_data_reference OR encoded_height_samples
  material_data_reference (optional)
  terrain_version
  collision_version

WaterBody
  water_body_id
  world_id
  region_id
  type
  boundary
  surface_model
  surface_elevation (for a flat/base plane)
  visual_profile_id
  wave_profile_id
  current (optional)
  water_body_version

TerrainEdit
  world_id
  region_id
  chunk_id
  expected_terrain_version
  edit_operation
  resulting_terrain_version
  actor_id
  committed_at
```

Implementation must choose bounded chunk dimensions, encoding, compression and asset-reference strategy after inspecting the Viewer heightfield format and backend asset pipeline. Do not prematurely freeze a binary wire format in this document.

## 5. Derived water queries

For a flat water surface:

`surface_z = water_body.surface_elevation`

`bottom_z = terrain.get_height(x, y)`

`depth = max(0, surface_z - bottom_z)`

For a spatially varying surface, `surface_z(x,y,t)` may include deterministic wave displacement for visual contact, but gameplay depth should use a stable base surface model to avoid collision and movement jitter from render-frequency waves.

A query must distinguish:
- no matching water body;
- point outside the water body's horizontal boundary;
- point inside the water body but above its surface;
- point submerged;
- missing/unloaded terrain data (unknown, not zero depth).

Unknown terrain must not be interpreted as an infinitely deep ocean or as valid walkable ground.

## 6. Character water-state rules

The movement system evaluates the avatar's collision capsule/body sample points against the selected water volume:
- `dry`: no water contact;
- `wading`: lower body intersects shallow water and ground support remains;
- `swimming`: body is buoyantly supported in water and not grounded;
- `diving`: avatar is submerged below the surface; head/eye submersion controls underwater camera effects;
- `grounded_underwater`: optional presentation/gameplay substate when the avatar stands on the seabed.

Do not infer the complete avatar state from its root point alone. Use capsule/body sample points and authoritative terrain collision. State transitions need hysteresis to prevent rapid flicker at the waterline.

The first implementation must support entering water from land, swimming away from shore, reaching/colliding with the seabed, and returning to land. Advanced buoyancy, currents, boats and fluid simulation are later enhancements.

## 7. Multiplayer and persistence

Persist:
- terrain chunk content/version and material references;
- water-body definitions and versions;
- committed terrain edits and relevant audit metadata.

Replicate:
- terrain chunk references/version changes and edit deltas;
- water-body configuration/version changes;
- avatar position/velocity or movement state according to the world protocol;
- water-state transitions when relevant to remote presentation/gameplay.

Do not replicate per-frame wave vertices, normal maps or shader animation. Clients render waves locally from shared water profile parameters and a synchronized world-time reference where deterministic alignment is required.

Durable terrain edits must not be acknowledged as committed until persistence succeeds. Clients must be able to request or receive a complete current chunk after missing deltas.

## 8. Performance and correctness requirements

- Terrain and water queries must be spatially indexed; never scan every chunk or water body per avatar tick.
- Terrain LOD and render meshes may differ from collision/query data, but their version and coordinate mapping must be explicit.
- Water rendering must be bounded by visible regions and use LOD.
- Terrain edits must invalidate affected collision, water-depth and visual caches.
- Water depth is derived from the current committed terrain version; cache keys must include terrain and water-body versions.
- Multiple clients in the same world must agree on base water surface, terrain elevation and water-body membership within documented numeric tolerances.

## 9. Acceptance tests for the first vertical slice

1. A flat seabed at `z=-10` under a surface at `z=0` reports 10 units of depth.
2. Lowering the same seabed to `z=-100` reports 100 units without editing water-body configuration.
3. Raising the seabed to `z=-2` reports 2 units.
4. A terrain edit increments the terrain version and invalidates derived depth/collision caches.
5. Negative terrain elevations survive serialization, persistence, reload and replication.
6. A point outside the water boundary is not classified as submerged even when its Z is below the surface.
7. An unloaded terrain chunk returns an explicit unknown result, not a fabricated depth.
8. An avatar can move from land into water, swim, contact the seabed and return to land without crossing terrain collision.
9. Two clients receive the same committed terrain/water versions and agree on water-body membership.
10. Wave animation remains client-rendered and does not generate per-frame backend replication traffic.

## 10. Delivery boundary

This document defines the cross-repository contract. It does not claim that terrain persistence, ocean rendering, swimming, diving, or multiplayer replication is implemented.

Backend work should first add versioned terrain/water domain models and persistence only when the existing world-instance and asset boundaries are ready. Viewer/UVW work should inspect and reuse the existing SL terrain/water rendering facilities where suitable, while implementing InRealm's independent spatial/water-volume semantics. Do not duplicate the SL water renderer blindly, and do not couple InRealm water depth to SL parcel/region assumptions.
