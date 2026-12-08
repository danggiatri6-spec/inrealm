# SL-Compatible Prim Count and Land Impact

Status: design contract (implementation not yet started)

## Decision

InRealm uses Second Life's Prim / Land Impact (LI) accounting model for parcel capacity. Do not introduce a separate Object Weight score as the user-facing land quota. The Viewer must display the familiar SL concepts: selected object LI, parcel capacity, used LI, and remaining LI.

This is an independent implementation of the accounting contract. It does not require InRealm to run the Second Life simulator, Havok, LSL VM, or SL grid services.

## Compatibility target

The target is behavioral compatibility with the current documented Second Life Land Impact rules, not an approximate formula invented from glTF triangle counts.

1. Legacy prim-only linksets that qualify for the legacy path are charged one LI per prim.
2. Objects that enter the modern accounting path use the three SL weight families:
   - Download / streaming weight
   - Physics weight
   - Server weight
3. Object LI is derived from the maximum of those three weights and rounded using SL's documented whole-LI behavior.
4. Linkset composition, root-prim constraints, physics shape type, scale, physical state, scripts, and material features must be represented where they affect SL's accounting path.
5. The exact trigger conditions and numeric algorithms must be pinned to a specific, reviewed SL source/documentation revision before the calculator is declared compatible. The official knowledge base currently documents Mesh, linked Mesh, non-Prim physics shape, and normal/specular map cases as modern-accounting triggers.

References:
- https://community.secondlife.com/knowledgebase/english/calculating-land-impact-r273/
- https://community.secondlife.com/knowledgebase/english/uploading-a-mesh-model-r274/
- https://wiki.secondlife.com/wiki/Mesh/FAQ
- https://wiki.secondlife.com/wiki/Mesh/Mesh_physics

## Important implementation constraint

A GLB/glTF file by itself does not contain enough information to reproduce every SL LI input. In particular, it does not define SL's server-side script cost, SL physics-shape semantics, SL mesh upload/LOD representation, or all SL-specific material flags.

Therefore:

- Do not calculate LI from triangle count alone.
- Do not assume glTF node count equals prim count.
- Do not silently treat missing physics/script/LOD metadata as zero cost.
- Do not claim exact SL compatibility until parity tests cover the supported asset classes.
- Preserve an explicit accounting provenance/status for each object: sl_imported_authoritative, inrealm_sl_compatible, or pending_metadata. A pending object must not bypass parcel capacity enforcement.

## Asset accounting metadata

The eventual object/linkset record needs enough normalized, versioned inputs to calculate and explain LI, including:

- Accounting algorithm/version and source profile.
- Linkset membership, root member, and legacy prim eligibility.
- Per-member primitive kind / mesh reference and dimensions.
- Mesh LOD payload metrics required by the pinned SL download-weight algorithm.
- Physics shape type and physics representation metrics.
- Physical/dynamic state.
- Script count and the SL server-weight inputs supported by the pinned model.
- Material feature flags that trigger modern accounting.
- Raw download, physics, and server weights; selected maximum; final rounded LI.
- Calculation timestamp and input digest, so edits invalidate stale LI.

Never trust a creator-supplied LI number as authoritative. It may be retained as an import hint and checked against a server-side calculation or a trusted SL-origin attestation.

## Parcel capacity and enforcement

Land parcel capacity is stored independently from object content. Each parcel needs a configured LI capacity and an authoritative used-LI total derived from its active rezzed linksets.

All create, rez, link/unlink, resize, physics-shape, material, script, and delete operations that can change LI must be serialized against the parcel's capacity. The server must calculate the proposed post-mutation LI and reject an operation that exceeds capacity. A Viewer-only counter is not enforcement.

For linksets crossing parcel boundaries, implement SL-compatible ownership/parcel attribution semantics only after those rules have been pinned by reference and tests; do not invent an attribution rule.

## Required API/UI behavior

- Parcel info: capacity, used LI, remaining LI.
- Object edit/build floater: selected linkset LI and, where available, Download / Physics / Server breakdown.
- Recalculate after any LI-affecting edit.
- Explain which weight determines the LI and why.
- Enforce quota server-side, including concurrent rez/edit requests.
- Keep avatar attachments outside parcel LI if following SL's documented parcel-accounting distinction.

## Conformance plan

Before calling the implementation SL-compatible, add a fixture corpus with expected results sourced from SL-observed objects or official source-derived test vectors:

- Legacy prim-only single prim and multi-prim linksets.
- Mesh-only linksets at multiple scales and LOD configurations.
- Mixed prim + mesh linksets.
- Physics shape variants: Prim, Convex Hull, and None where permitted.
- Physical vs nonphysical linksets.
- Scripted vs unscripted linksets.
- Normal/specular material feature trigger cases.
- Link/unlink and root-prim changes.
- Rounding boundary cases.
- Parcel capacity races and rollback behavior.

The calculator should be versioned so later SL rule changes do not silently rewrite historical accounting. Existing objects must be recalculated under an explicit migration policy.

## Out of scope

- Reimplementing the SL simulator or its authoritative world state.
- Requiring SL's Havok server or LSL VM.
- Using GPU render cost as a substitute for SL Download Weight.
- A separate proprietary user-facing InRealm object-weight quota.
- Payment processing. Parcel entitlement and payment are separate concerns.
