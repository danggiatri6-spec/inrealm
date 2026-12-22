# Creator Asset Store and Deterministic Scene Build — v1

Status: implementation contract for the next Creator backend increment. This extends Creator source projects without duplicating Save/Save As and reuses the existing Scene Delivery ingest/origin pipeline.

## 1. Data model boundaries

- **Source project/revision:** editable JSON document and immutable revision history (already implemented in the Creator source-project slice).
- **Creator asset:** immutable, versioned binary object uploaded by its owner; identified by an opaque asset ID and content digest.
- **Build record:** immutable result for one source project revision, target and builder version.
- **Scene Package:** runtime delivery artifact published through existing scenedelivery.IngestPackage and private-origin grant flow.
- **SL product build:** a separate future exporter and artifact format. An InRealm GLB package is never labelled SL-ready.

A source revision references asset IDs and exact asset versions. It must not embed mutable URLs or depend on "latest" asset resolution.

## 2. Asset lifecycle

1. Creator requests an upload session with filename, media type, declared size and SHA-256.
2. Server enforces authenticated owner, per-file and per-project quotas, supported media types and a short upload expiry.
3. Bytes enter quarantine. The server streams the upload, computes SHA-256 and checks actual size against the declaration.
4. Validation rejects path traversal, symlinks, archive expansion, unsupported binary types and digest mismatch.
5. A successful asset is promoted atomically to immutable storage; metadata records owner, asset ID, version, media type, size, digest and validation status.
6. Project revisions may reference only assets owned by that Creator or covered by an explicit reusable grant.

Do not use an SL UUID, a cache filename or a digest as proof of ownership. SL cache ingestion is not part of this v1 asset API.

## 3. Source document contract

The first InRealm buildable source document should be a bounded, versioned JSON object:

- schema_version: exact source schema.
- scene_id and scene_version: stable package identity and version.
- scene_asset: exact Creator asset ID/version for a validated GLB.
- optional collision_asset and heightmap_asset: exact asset ID/version references.
- coordinate_system: gltf_y_up or sl_z_up.
- spawn: finite local position and yaw.
- ground_z, license and source attribution.

The build validator resolves every asset reference under the authenticated Creator's grants and validates the stored digest again before packaging. Unknown schema fields are rejected for the first build schema.

## 4. Deterministic build

Build input is exactly:
- immutable source project ID and revision;
- target platform (inrealm for v1);
- builder semantic version.

The builder must not read mutable project state, unpinned asset versions, wall-clock values, random IDs or external URLs. It emits:
- normalized scene_manifest.json;
- pinned GLB and optional CSV collision/heightmap assets;
- source project/revision, target, builder version and output digest in the build record.

Manifest serialization uses stable field order and canonical numeric formatting. Identical source revision + identical pinned asset bytes + identical builder version must produce identical manifest and output digest.

The builder writes to a temporary staging directory, validates the complete package, then calls the existing immutable ingest boundary. A package version collision is a hard failure; published bytes are never overwritten.

## 5. HTTP surface (proposed v1)

- POST /api/v1/creator/assets/uploads — create bounded upload session.
- PUT /api/v1/creator/assets/uploads/{uploadID} — stream bytes to quarantine.
- POST /api/v1/creator/assets/uploads/{uploadID}/complete — verify digest and promote immutable asset.
- GET /api/v1/creator/assets — list the authenticated Creator's assets.
- POST /api/v1/creator/scenes/{projectID}/builds — build an exact source revision and target.
- GET /api/v1/creator/scenes/{projectID}/builds/{buildID} — inspect immutable build result.

All ownership derives from the authenticated principal. The client cannot submit an owner ID, arbitrary storage path, package origin URL or grant claims.

## 6. Delivery and authorization

A successful InRealm build is published using the existing Scene Package and Scene Delivery v1 records. The viewer receives bytes only through a short-lived, scope-limited download grant and the private origin. Build completion does not automatically make a package public or deploy it to a customer's World.

Creator product purchase/claim, customer deployment and monthly hosting remain separate entitlements and lifecycle records.

## 7. Required tests

- Upload size/digest mismatch, expired upload, duplicate completion and cross-owner access fail closed.
- A revision cannot reference an unowned or unpinned asset.
- Updating an asset creates a new immutable version and does not change old revisions.
- Same revision/assets/builder version yields identical manifest and package digest.
- Invalid GLB, path traversal, symlink, oversized assets and undeclared package files are rejected.
- Successful build round-trips through the existing private origin using a valid grant.
- Rebuilding an already published package version never overwrites it.
