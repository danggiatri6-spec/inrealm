# Creator Asset Store and Deterministic Scene Build — v1

Status: incremental implementation. Creator source projects, immutable asset-version pins and Scene Delivery ingest already exist. Deterministic v1 manifest generation is implemented; authenticated build orchestration and Creator asset upload/promotion remain follow-up work.

## 1. Data model boundaries

- **Source project/revision:** editable JSON document and immutable revision history.
- **Creator asset:** immutable, versioned binary object uploaded by its owner; identified by an opaque asset ID and content digest.
- **Build record:** immutable result for one source project revision, target and builder version.
- **Scene Package:** runtime delivery artifact published through existing scenedelivery.IngestPackage and private-origin grant flow.
- **SL product build:** a separate future exporter and artifact format. An InRealm GLB package is never labelled SL-ready.

## 2. Existing immutable asset references

The current Creator schema stores asset identity and immutable version rows in `creator_assets` and `creator_asset_versions`. Source revisions pin exact versions through `creator_scene_revision_assets`. Composite ownership foreign keys prevent a revision from pinning another owner's asset. Updating an asset must create a new version row; existing versions are immutable.

No SL UUID, cache filename or digest is accepted as proof of ownership. SL cache ingestion is outside this v1 build boundary.

## 3. Source document contract

The first buildable source document is a bounded, versioned JSON object:

- `schema_version`: exact source schema.
- `scene_id` and `scene_version`: stable package identity and version.
- `scene_asset`: exact Creator asset ID/version for a validated GLB.
- optional `collision_asset` and `heightmap_asset`: exact asset ID/version references.
- `coordinate_system`: `gltf_y_up` or `sl_z_up`.
- `spawn`: finite local position and yaw.
- `ground_z`, `license` and source attribution.

A build must resolve every reference under the authenticated Creator's grants and re-check the stored digest before packaging. Unknown source-schema fields must be rejected.

## 4. Deterministic manifest generation

`scenedelivery.BuildManifestV1` now creates the exact v1 manifest accepted by the existing package validator. Its input is a typed value containing pinned scene/collision/heightmap paths and SHA-256 values, coordinate system, spawn/ground values, license and attribution.

The generator:
- emits a struct with a fixed field order rather than a map;
- rejects invalid identifiers, unsupported coordinate systems, unsafe paths, missing or malformed digests, invalid optional-asset pairs and non-finite numeric values through the same decoder used by package delivery;
- normalizes negative zero before serialization;
- includes no clock, random identifier, external URL or mutable `latest` reference.

Identical typed inputs therefore produce identical manifest bytes. This is the deterministic serialization primitive, not yet the complete Creator Build endpoint.

## 5. Remaining build orchestration

The next implementation slice must:
1. Load an exact owner-authorized source project revision.
2. Resolve its exact asset pins and immutable storage keys.
3. Stream each asset from immutable storage while rechecking size and SHA-256.
4. Construct a staging package using normalized logical paths.
5. Call `scenedelivery.BuildManifestV1`, then `scenedelivery.IngestPackage`.
6. Persist an immutable build record keyed by source project, revision, target and builder version.
7. Return a build result without making the package public or deploying it to a customer's World.

Package/world identity must be resolved through existing package entitlement and deployment contracts. The caller must never supply an arbitrary storage path, owner ID, origin URL or download-grant claims.

## 6. Required tests

- Deterministic manifest bytes for identical pinned inputs, including negative-zero normalization.
- Invalid coordinate system, unsafe paths, malformed digests, incomplete optional assets and non-finite numbers are rejected.
- Upload size/digest mismatch, expired upload, duplicate completion and cross-owner access fail closed.
- A revision cannot reference an unowned or unpinned asset.
- Updating an asset creates a new immutable version and does not change old revisions.
- Same revision/assets/builder version yields identical manifest and package digest.
- Invalid GLB, path traversal, symlink, oversized assets and undeclared package files are rejected.
- Successful build round-trips through the existing private origin using a valid grant.
- Rebuilding an already published package version never overwrites it.
