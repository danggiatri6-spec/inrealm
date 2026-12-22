# Creator Source Projects, Save As & SL-First Delivery — v1

**Status:** MVP implementation contract. This document describes the first Creator source-project backend slice; it does not claim that a visual Creator editor or SL exporter is already complete.

## 1. Delivery priority

The first commercial objective is to create products that Second Life residents can actually use. InRealm's independent virtual-world capabilities and UVW integration remain architectural destinations, not blockers for the first SL-compatible product release.

The first delivery sequence is:

1. Creator can create and persist an editable Scene source project.
2. Creator can Save, creating an immutable source revision.
3. Creator can Save As, creating a separate project from a selected source revision.
4. Creator can prepare and validate an SL-compatible product build.
5. The SL-compatible build can be delivered to a Second Life user through an authorized workflow.
6. InRealm Scene Package publishing and Skybox deployment remain a separate runtime delivery target.

Do not mark a feature complete merely because its metadata API exists. A usable product requires a tested build/export and delivery path.

## 2. Source project versus published product

These are different records with different lifecycles:

- **Creator Source Project:** editable working project owned by a Creator.
- **Source Revision:** immutable snapshot of the project document at a point in time.
- **Platform Build:** immutable output produced for a named target, such as secondlife or inrealm.
- **Product Listing / Delivery:** commercial offer and delivery record, implemented later.

A published InRealm Scene Package is not the editable Creator source project. Do not use world_scene_packages as the source-project table and do not edit published package bytes in place.

## 3. Save semantics

**Save — PUT /api/v1/creator/scenes/{projectID}**

- Requires expected_revision.
- Creates a new immutable revision (current_revision + 1).
- Does not overwrite prior revisions.
- Returns 409 revision_conflict when the caller's expected revision is stale.
- The source document must be a JSON object with a required schema_version.
- Initial document size limit is 1 MiB.

**Save As — POST /api/v1/creator/scenes/{projectID}/save-as**

- Requires a destination name and an explicit source_revision.
- Creates a new project ID, owned by the authenticated Creator.
- Copies the selected immutable source snapshot into revision 1 of the new project.
- Records source project and source revision lineage.
- Leaves the source project and all its revisions unchanged.
- Reuses immutable asset references contained in the document; it does not duplicate binary asset objects.
- A missing or unavailable source revision returns 409 source_revision_unavailable.

Save As is a new project, not a new revision of the original project. Subsequent edits to either project are independent.

## 4. Asset and rights boundaries

The source document may reference assets by stable IDs and immutable versions. This API stores the editable scene document and its revision history; it is not an asset upload endpoint or a license grant.

- Do not ingest SL cache files or third-party SL creator content without explicit rights and an authorized acquisition path.
- Do not treat a UUID, object name, URL or content hash as proof of ownership.
- Save As may reuse asset references only within the Creator's existing rights.
- Platform builds must record source project/revision, target platform, builder version, output digest and validation report.
- A new SL build must be produced by an explicit SL-compatible exporter; a GLB or InRealm Scene Package is not automatically a valid SL product.

## 5. First SL-compatible product target

The initial Creator product scope should be deliberately narrow and testable:

- static architectural products such as a house or room shell;
- static furniture and decorative objects;
- supported materials/textures and object transforms;
- a documented SL upload/rez workflow and permission expectations.

Interactive furniture, animation, LSL behavior, complex linksets, avatars and automatic Marketplace delivery are follow-on capabilities. Existing SL furniture without source rights or LSL source remains SL-native and is not promised to be converted.

For every supported product type, define the SL export contract, object/linkset structure, texture/material mapping, physics representation, Land Impact measurement procedure and in-world acceptance test before declaring the type supported.

## 6. Runtime separation

The same Creator source project may later produce multiple target builds, but those builds are separate artifacts:

- secondlife: SL-compatible object/product package.
- inrealm: InRealm Scene Package and runtime assets.
- uvw: future UVW-native build.

A successful build for one target does not imply compatibility with another. SL Land Impact is not InRealm Prim usage. Do not use SL coordinates or object IDs as InRealm world identity.

## 7. Security and consistency

- Every project read/write is scoped to the authenticated owner_user_id.
- The server derives the owner from the authenticated principal, never from request JSON.
- Source revisions are append-only.
- Save uses optimistic concurrency and a transaction that inserts the revision and advances the project pointer atomically.
- Save As copies the selected source revision and creates the destination project in one transaction.
- Source documents are bounded and schema-versioned. The initial API stores an opaque versioned document; domain-specific validation and asset-reference validation must be added before public Creator release.
- Project data is not automatically public or deployable.

## 8. Explicitly deferred

- Creator visual editor and browser UI.
- Asset library, upload scanning and rights verification.
- SL package builder/exporter and in-world Rezzer workflow.
- Marketplace, payments, sales and automatic delivery.
- Luau execution, LSL compatibility execution and UVW build target.

These are deferred to keep the first milestone focused on a real SL-usable product rather than an incomplete general-purpose platform.
