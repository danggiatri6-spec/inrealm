# InRealm Ecosystem, Deployment Billing & UVW Bridge — v1

**Status:** Architecture/product supplement. This document defines requirements; it does not claim the described marketplace, billing or bridge is implemented.

## 1. Product direction

InRealm is an independent virtual-environment creation, deployment and commerce platform. Second Life is an initial acquisition and compatibility channel, not the platform's architectural foundation or only operating environment.

It serves three customer paths:

1. **SL land owners:** subscribe to InRealm environment enhancement and make their existing land more attractive using an InRealm Scene. They retain SL land ownership and SL-native objects; the subscription does not transfer parcel ownership or control to InRealm.
2. **Skybox / Estate operators:** subscribe to deploy InRealm environments into spaces they operate and may bundle the enhancement into their own rental offering.
3. **Native InRealm Players:** use InRealm rooms/worlds without owning SL land or holding an SL account.

Creators use InRealm to create houses, furniture, buildings, decor, interactive objects and complete environment Scenes. Where rights and technical compatibility permit, a Creator may publish platform-specific builds for InRealm and SL from a common, versioned source project. UVW is a future independent runtime destination for eligible ecosystem assets.

## 2. Product surfaces and responsibilities

| Surface | Responsibility |
|---|---|
| InRealm Studio / Creator tools | Create, edit, validate and version source projects and Scene Packages |
| Creator Marketplace | Product listings, sale/rental offers, creator ownership and license terms |
| Deployment Manager | Deploy eligible products/Scenes to land enhancement, Skybox, InRealm room or native world |
| Prim Metering & Billing | Measure billable deployed InRealm Prim units and produce auditable monthly usage |
| InRealm Runtime | Authoritative world state, entities, interactions, permissions and live synchronization |
| SL adapter / Hybrid Viewer | Resolve authorized SL-space bindings and render InRealm environments alongside SL |
| UVW interoperability bridge | Exchange eligible assets and verifiable rights claims with the independent UVW platform |

These are logical domains. Keep the current modular-monolith deployment until scale or operational evidence justifies service extraction.

## 3. Roles and authority

- **Platform Admin:** platform-wide policy, Estate creation and delegation of scoped Estate Owner authority.
- **Estate Owner / Operator:** manages only delegated Estates, Skyboxes, room inventory, space bindings and operator offers.
- **Creator:** owns or controls creator source projects and product listings; publishes immutable versions and license offers.
- **Player / Customer:** owns or rents room/service entitlements and obtains separate Scene/product usage entitlements.
- **Visitor:** receives access only; visitor status does not imply space-management, publishing or deployment authority.

A Player may own an SL parcel while renting only InRealm environment enhancement. A Skybox operator may rent deployment capacity and bundle the enhancement into its own space offer. Neither relationship transfers Creator IP rights.

## 4. Creator products and cross-platform builds

A Creator product is broader than a Scene. Product categories include:
- complete environment Scenes (terrain, water, vegetation, lighting and grouped content);
- houses and architecture;
- furniture and decor;
- interactive objects and devices;
- Avatar-related content, animation and behavior packages when their rights and runtime contracts are defined.

Each logical product receives a stable, immutable **Universal Asset ID**. A product has immutable source versions and one or more platform-specific build artifacts.

    Universal Asset ID
      └── Creator Source Version
            ├── InRealm Build (Scene Package / runtime assets)
            ├── SL Compatible Build (only when supported and licensed)
            └── UVW Native Build (future)

A shared source project does not mean one binary runs unchanged on every platform. Build adapters must explicitly handle model/material, coordinate, collision, animation, interaction and scripting differences.

- glTF/GLB is an exchange/build format for supported model content, not a complete world, commerce or behavior contract.
- InRealm Scene Package remains an InRealm runtime package.
- UVW-native formats and runtime contracts remain owned by UVW.
- SL builds must be validated against SL upload, material, physics and interaction capabilities. InRealm Prim units are not SL Land Impact (LI); never equate them.
- Existing SL creator assets are not automatically ingested, copied or converted. Only assets with explicit rights and a supported, authorized acquisition path may enter the InRealm catalog.

Creator copyright, source provenance, license terms and build lineage must survive platform builds.

## 5. Separate product rights from deployment rights

Do not collapse these into one entitlement:

1. **Product/Scene license:** permission to use a Creator product/version for a defined scope, duration and platform set.
2. **Space entitlement:** permission to use a room or operator-provided space.
3. **Environment service subscription:** permission to consume InRealm environment/runtime capacity for an eligible target space.
4. **Deployment authorization:** permission to place a specific product version into a specific target instance.
5. **Runtime quota:** the billable/allowed resource capacity for that deployment.

A room and a Scene are separate products. A Player may change a Scene without changing room ownership, SL Skybox binding or room transform. A Creator publishing a new version must not silently replace a deployed immutable version unless the license explicitly grants automatic upgrades.

Candidate domain records (not a migration commitment):
- creator_products, creator_product_versions
- platform_builds / product_build_artifacts
- product_offers, product_entitlements
- environment_subscriptions
- environment_deployments, deployment_bindings
- deployment_prim_usage, prim_usage_snapshots
- room_offers, room_entitlements, room_scene_selections
- transactions and an auditable ledger when commerce is enabled

Keep existing World, Scene Package and Skybox records compatible during incremental migration. Do not weaken current ownership, world visibility, entitlement or download-grant checks.

## 6. Deployment-based Prim metering

The recurring environment charge is based on **billable InRealm Prim units actually deployed**, not SL parcel area, number of SL parcels, Skybox count, Avatar count, raw mesh count or SL Land Impact.

The exact Prim definition is a versioned platform contract and must be frozen before billing implementation. Recommended starting rule:

- A billable Prim is a platform-defined, independently placeable/deployable InRealm object instance represented in a validated deployment manifest/runtime entity model.
- A mesh, material, texture, triangle, node or draw call is not automatically a Prim.
- A multi-mesh house may be one or multiple billable Prims according to its published object/placement manifest, not renderer mesh count.
- Repeated instances count per deployed instance unless a published plan explicitly defines otherwise.
- Shared immutable package storage is not billed as deployed Prim usage merely because it is saved in a Creator library.
- A published but undeployed Scene Package incurs no deployment Prim charge.
- Multiple active deployments are metered separately and aggregated according to customer/account policy.
- Deleting or suspending a deployment stops future usage from the effective state-change time; closed billing periods remain auditable.
- Replacing a Scene creates a revisioned deployment change. Usage is calculated from accepted active deployment state, with an explicit proration policy.

The backend is authoritative. It derives counts from validated package manifests and accepted deployment/entity state, records immutable usage snapshots, and rejects client-submitted totals as billing authority. Viewer-side counts are diagnostic only.

Metering records should include customer, deployment, target type and ID, product/source version, build digest, metering-rule version, billable count, effective interval, snapshot time and reason for change. Define idempotent reconciliation and audit trails before collecting real money.

Do not set final price bands here. Included allowance, overage, proration, grace period, suspension and dispute policy require a separate commercial decision.

## 7. Land enhancement and Skybox are deployment targets, not platform boundaries

Treat SL land enhancement, Skybox enhancement, native InRealm rooms and future UVW spaces as different target adapters over the same deployment/entitlement/metering domain.

- An SL land owner can subscribe and bind an authorized SL-space region to an InRealm deployment without surrendering SL land ownership.
- A Skybox operator can manage bindings only within its delegated Estate/operator scope.
- Skybox coordinate resolution is one discovery/activation mechanism; it is not a prerequisite for native InRealm or UVW deployments.
- Keep SL region-local coordinates and InRealm/UVW world transforms as separate coordinate domains.
- The Viewer may request resolution and render a deployment, but it cannot self-assert SL ownership, deployment rights, Prim totals or subscription status.
- SL-native furniture and existing SL assets remain SL-native unless an explicit, rights-cleared bridge is implemented. New Creator products may have separate SL and InRealm builds.

## 8. InRealm ↔ UVW ecosystem contract

InRealm is the initial Creator/commerce/deployment ecosystem. UVW is an independent virtual-world runtime/platform that should be able to accept eligible InRealm ecosystem assets as UVW-native builds.

InRealm remains authoritative for its Creator product catalog, source provenance, creator ownership records, offers, orders and InRealm-originated entitlements. UVW remains authoritative for UVW runtime execution, world state, Avatar/runtime behavior and UVW-specific policy.

The bridge exchanges versioned, signed and least-privilege data rather than sharing databases:
- Universal Asset ID and immutable source/version/build identifiers;
- content digest, manifest schema version, dependency list and provenance;
- platform compatibility declarations and required runtime capabilities;
- Creator/rights metadata and explicit permitted platform scope;
- entitlement claims or online verification reference, including subject, asset/version, scope, expiry/revocation reference and issuer;
- download capability scoped to exact immutable bytes.

An InRealm purchase does not automatically grant UVW rights. The product license must explicitly include UVW, or the rights holder must issue an additional grant. SL-only or third-party-restricted content must not be promoted into UVW without permission. Runtime access must fail closed when required authorization cannot be verified.

Do not make UVW depend on the InRealm API or database to run a world. UVW may validate a signed entitlement, use a bounded verification cache, or import a rights-cleared asset into its own catalog according to a future contract. InRealm commercial policy must not be copied into UVW engine/runtime modules.

## 9. Delivery sequence and implementation gates

1. **Document and preserve boundaries:** retain the current World-scoped Scene Package and Skybox flow while specifying product identity, source/build lineage, rights and deployment concepts.
2. **Creator foundation:** validate/scan/quarantine packages; add creator ownership, immutable source versions, platform build metadata and publish workflow.
3. **Deployment and metering:** implement deployment records and authoritative Prim-rule versioning; first produce non-billing usage reports and reconcile them against runtime state.
4. **Commercial lifecycle:** add offers, product/room/service entitlements, monthly invoices/ledger, refunds, expiry, suspension and audit only after policy and compliance review.
5. **Cross-platform publishing:** add build adapters and capability validation for InRealm and supported SL outputs.
6. **UVW handoff:** implement a versioned asset/rights exchange contract and one end-to-end UVW import of a rights-cleared InRealm asset before claiming portability.

Do not implement payment collection or production monthly billing merely from this supplement. Each stage needs code, tests, security review and operational acceptance.

## 10. Non-goals and safety constraints

- No immediate database merge between InRealm and UVW.
- No immediate dependency on UVW Runtime for InRealm production.
- No automatic conversion or redistribution of SL-native or third-party assets.
- No claim that a Creator source file guarantees identical rendering/behavior across platforms.
- No billing based on client-reported Prim counts or renderer mesh counts.
- No automatic transfer of all InRealm licenses to UVW without checking actual license scope.
- No microservice split before modular boundaries and workload justify it.
