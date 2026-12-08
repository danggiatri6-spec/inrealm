# SL-Compatible Prim Count and Land Impact

Status: calculator core and parcel-capacity formula implemented; trusted modern-weight generation and transactional rez/quota enforcement remain outstanding.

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


## Pinned compatibility profile (research checkpoint: 2026-12-08)

The initial compatibility profile is based on the currently published Second Life rules and the documented 2024 grid-wide Download Weight adjustment. It is a source profile, not yet a claim of bit-for-bit parity with the live simulator.

### Rules that are sufficiently specified

- Legacy eligible prim-only linksets retain one LI per prim.
- Modern-path LI is the maximum of Download, Physics, and Server weight.
- The displayed whole LI uses nearest-whole-number rounding; published examples show 1.48 -> 1 and 1.52 -> 2. Exact half-way tie behavior must be confirmed with source or observed fixtures before implementation.
- Modern-path triggers include uploaded mesh, a linkset containing mesh, any member with Physics Shape Type other than Prim, and normal/specular map use.
- Root prim cannot use Physics Shape Type None.
- Scale affects Download and can affect Physics weight.
- Render/Display weight is informational and is not part of LI.

### Download-weight compatibility checkpoint

Second Life announced a 15% reduction to mesh Download Weight in the April 2, 2024 grid update. The announcement states that this affects static rezzed mesh objects, but not Animesh, primitives, or sculpties. The InRealm compatibility profile must model this as an explicit versioned factor, not silently bake it into generic GLB triangle math.

The documented Download Weight model uses the SL mesh asset representation, LOD payload byte sizes, object radius/scale, LOD visibility ranges, and metadata/minimum-size adjustments. A plain GLB does not preserve the same compressed SL mesh payload, so an InRealm-native GLB cannot be claimed exactly equivalent by applying the SL formula to GLB bytes or triangle counts.

### Server-weight source caution

The public Mesh Server Weight wiki page explicitly labels its formula preliminary/out of date. Historical forum explanations are not an authoritative current formula. Do not implement a server-weight formula from those historical values. Pin the current viewer/server implementation or collect authoritative SL-observed fixtures first.

### Implementation gate

Before enabling authoritative quota enforcement for modern-path assets, the project must have:
1. A reviewed algorithm profile with source revision/date and explicit 2024 Download Weight factor.
2. Trusted inputs for SL-origin objects, or a clearly labeled InRealm-native compatibility profile.
3. Golden fixtures covering legacy and modern-path cases, including rounding boundaries and 2024-exempt asset classes.
4. A fail-closed policy for missing inputs: unknown modern-path LI is pending and cannot be rezzed into a quota-enforced parcel as zero-cost.

References:
- https://community.secondlife.com/news/featured-news/increased-land-impact-allowance-is-here-r1495/
- https://wiki.secondlife.com/wiki/Mesh/Download_Weight
- https://wiki.secondlife.com/wiki/Mesh/Mesh_Server_Weight
- https://wiki.secondlife.com/wiki/Viewerhelp:Build_Tools_-_Advanced


## Parcel quota integration contract

The parcel allocation model is tracked separately in PR #23 (`feat/sl-style-land-parcels`). LI accounting must attach to that parcel model; do not create a second land/parcel subsystem.

When the parcel schema is integrated, it must provide:
- `capacity_li`: the parcel's configured SL-style land capacity.
- A server-authoritative used-LI value derived from active rezzed linksets attributed to the parcel. A cached aggregate may be maintained for reads, but it must be reconcilable against object records.
- Per-linkset calculated LI, calculation profile/version, provenance, weight breakdown, and input digest.
- A pending/unknown accounting state that is never interpreted as zero LI.

Every operation that can alter parcel usage (rez, delete, move across parcels, link/unlink, resize, physics shape, material trigger, script state) must lock the affected parcel rows in deterministic ID order, calculate the complete post-operation usage, enforce capacity, and persist object mutation plus quota change in one PostgreSQL transaction. A failed quota check must leave both object state and usage unchanged. Cross-parcel moves must lock both source and destination parcels in the same deterministic order.

The land allocation PR currently has its own migration numbered 016, while the runtime replication work also uses migration 016 on its separate branch. Resolve migration numbering during integration/rebase; do not merge two distinct migration files with the same sequence. The LI feature should build on the integrated parcel schema rather than guessing a parallel migration chain.

No parcel capacity column or enforcement is implemented by this documentation change.


## Calculator foundation (implemented)

Package: `internal/landimpact`.

- Legacy eligible prim-only linksets calculate directly from the total prim count.
- A linkset enters the modern path if it contains mesh, any member uses a physics shape other than Prim, or normal/specular maps are used.
- The modern path consumes trusted, versioned, linkset-aggregated Download / Physics / Server weights and selects the maximum.
- Root physics shape is validated separately: the root must be Prim or Convex Hull; child prims may use None.
- Modern results have a minimum displayed LI of one and use nearest-whole rounding.
- Missing/untrusted modern weights fail closed with `ErrUnknownWeights`; GLB triangle count and file size are not accepted as substitutes.
- The calculator records profile ID/version and weight provenance in its result.

This is a calculator core, not yet a full SL mesh-weight implementation. The 2024 static-mesh Download Weight adjustment must already be reflected in trusted Download Weight inputs. Animesh/animated and sculpted assets must use the correct exemption behavior in the trusted weight producer. The exact half-way rounding behavior and minimum-one edge cases remain golden-fixture gates against SL-observed objects before claiming bit-for-bit parity.

### Calculator scope boundary

The current package does not parse SL mesh assets, compute LOD Download Weight, calculate collision/Physics Weight, or derive current Server Weight from scripts. It also does not persist linksets, maintain parcel usage, or enforce parcel capacity. Those are subsequent slices.


## Parcel capacity calculator (implemented)

Package `internal/landimpact` now also provides:
- `CalculateParcelCapacity`: region capacity × authoritative parcel area / 65,536 m² × object bonus, floored to an integer and capped at the region capacity.
- `CalculateOwnerPoolCapacity`: the same proportional calculation for the sum of parcels held by one owner or deeded group in one region.
- Input validation for region capacity, parcel area and object bonus (1.0–10.0).
- Golden examples for 512 m² Mainland at 22,500 region LI (175), 2,048 m² on a 20,000 LI private region (625), 512 m² Homestead at 5,000 LI (39), object bonus, and region-cap clamping.

The area must be derived from backend-owned 4m × 4m parcel cells. The calculator does not persist owner pools or enforce rez operations; those remain backend transaction work.
