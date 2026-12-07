# Product Backend Requirements — Migrated Architecture Baseline

**Status:** Product requirements migrated; implementation is tracked separately in the roadmap.  
**Canonical home:** InRealm backend repository.  
**Source documents:** `SL-Miniature-Viewer/docs/CORE_DEVELOPMENT_BLUEPRINT.md`, `OTHERLIFE_UVW_STRATEGIC_POSITIONING.md`, and backend-relevant sections of `ARCHITECTURE.md`.

This document migrates the backend/product requirements that were previously mixed into the SL Viewer planning repository. It does not claim that the described services already exist.

## 1. Product and technology boundaries

The platform has three distinct responsibilities:

- **Otherlife / InRealm product backend:** user accounts, identity linking, social relationships, world catalog, ownership, access policy, activities, content, creator workflows, economy and product operations.
- **InRealm World Runtime:** reusable server-authoritative world execution, entities, interactions, persistence and realtime state distribution.
- **UVW:** reusable engine/runtime technology such as avatar, renderer, physics, animation, scene and networking primitives. UVW must not own Otherlife-specific account, pricing, entitlement or business policy.

Second Life is an optional compatibility ecosystem and integration source, not a dependency of InRealm. Native InRealm users must be able to register and enter worlds without an SL account or SL Viewer.

The SL Viewer is a client/adapter. It must not become the authority for InRealm identity, permissions, ownership, economy or shared world state.

## 2. Identity and account model

1. InRealm owns an internal immutable `user_id`; this is the primary identity key for all product data.
2. Authentication credentials and external identity-provider subjects are separate from the internal user ID.
3. Production authentication must use a verified identity provider integration (OIDC/OAuth or another explicitly reviewed provider). A client-supplied UUID or header is never proof of identity.
4. An SL UUID may be stored only as an explicitly user-authorized external account association. It is not an SL password, session token or reusable login credential.
5. Account linking and unlinking must be auditable, revocable and protected against account-takeover/confused-deputy flows.
6. A user with no SL account must have full access to the native InRealm registration and world-entry journey, subject to normal product policy.

## 3. World and instance domain

Keep durable product spaces distinct from running simulations:

- **World:** durable product-level space with owner, type, template, policy, lifecycle and configuration.
- **World instance:** one active runtime execution of a world. A world may have zero, one or multiple instances according to product policy.
- **Region / spatial partition:** a bounded partition within an instance for streaming, interest management and operational scaling.
- **Entity:** a durable or transient object/avatar/interactive item represented by a platform identity and runtime state.
- **Session:** authenticated client connection and its current world/instance membership.

Required identifiers include `user_id`, `world_id`, `instance_id`, `region_id`, `entity_id` and `session_id`. They must not be conflated with SL UUIDs or Viewer-local object IDs.

A world lifecycle must support at least draft, active, suspended and archived states. Lifecycle transitions require server-side policy; a client cannot activate or publish a world merely by changing a request field.

## 4. Resident and Commercial product spaces

Resident and Commercial are product entitlements and policy profiles over the same world model and runtime. Do not create two incompatible simulation engines.

### 4.1 Resident

A Resident obtains a private living space based on a curated, predesigned landscape/template. Landscape examples include ocean, grassland, forest, desert and farmland.

The product promise is a ready-to-live-in place, not unrestricted land development. The resident can:

- furnish and personalize the space within allowed placement and resource limits;
- own or use approved furniture and decorations;
- invite friends and visitors;
- manage visitor access and basic privacy settings;
- save and return to the same persistent living space.

Resident defaults should not grant full terrain sculpting, unrestricted parcel subdivision, global scene editing or unlimited object placement.

### 4.2 Commercial

A Commercial owner receives broader authoring and operating capabilities for a business world, such as a city, club, shop, resort or event venue.

Subject to platform policy, Commercial capabilities may include:

- terrain and environment editing;
- scene and parcel layout;
- object placement, removal and transformation at larger quotas;
- public access, visitor policy and operating schedules;
- commercial content, events and creator workflows;
- delegated staff roles and scoped permissions.

Commercial is not an automatic grant of unlimited compute, storage, asset rights or traffic. It is a capability/quotas profile with explicit limits and upgrade paths.

### 4.3 Shared policy implementation

Represent differences through capability grants, quotas, templates and policy versions. Examples of capability keys:

- `world.view`, `world.invite`, `world.manage_members`
- `scene.place_object`, `scene.edit_own_object`, `scene.edit_any_object`
- `terrain.view`, `terrain.edit`, `environment.edit`
- `visitor.manage`, `staff.manage`, `event.manage`
- `asset.upload`, `asset.publish`, `commerce.manage`

The examples are candidate vocabulary, not yet a finalized public API. Policies must be evaluated server-side and versioned so future plan changes do not silently reinterpret old ownership records.

## 5. Ownership, membership and permissions

- A world has one accountable owner at a time; ownership changes require an explicit audited transfer workflow.
- Membership roles and capability grants are separate concepts. A role is a convenient bundle; a capability is the actual permission checked by a command.
- Suggested membership roles: owner, admin, editor, resident/member, visitor and staff where applicable.
- World owners can delegate only within their own authority and cannot grant platform-level capabilities.
- Visitor access can be public, invite-only, member-only or temporarily disabled.
- Private/draft/suspended worlds must not leak through public listing or detail endpoints.
- Every state-changing API and runtime command checks both world membership and the exact capability needed.
- Administrative overrides must be explicit, audited and separately authorized.

## 6. Social, invitations and activities

The product backend, not the Viewer, owns native social relationships:

- friend requests and accepted friendships;
- blocks and safety controls;
- world and event invitations;
- group membership and roles;
- presence visibility and privacy settings;
- activity/event definitions, registration and attendance.

An SL friend list or SL group is not silently imported. Any future import or linking requires user consent and a reviewed platform-policy basis.

Invitation tokens must be unguessable, scoped, expiring, revocable and limited by the inviter's authority. Accepting an invitation must re-check the target world state and eligibility.

## 7. Creator content, assets and interactive objects

InRealm manages its own asset catalog and creator rights records. Each asset reference needs an owner/creator, content type, version, storage key, hash, license/usage policy, visibility and lifecycle state.

The backend may store metadata and authorized InRealm-native content. It must not extract, copy, persist, upload, distribute or relay SL creator assets without explicit rights and platform permission. Viewer cache behavior does not grant InRealm permission to ingest those files.

For MVP interactive content, prefer declarative, schema-validated components and an allowlisted action model. A later sandboxed scripting runtime (for example Luau or QuickJS/TypeScript after a security review) may be evaluated. Do not expose arbitrary server code execution or trust a client to run authoritative scripts.

Furniture and interactive objects should use server-defined interaction contracts: object identity, available actions, required capabilities, state schema, cooldown/rate limits and authoritative state transitions.

## 8. Server-authoritative runtime and realtime protocol

Clients submit intent. The server authenticates the session, resolves world/instance membership, authorizes the operation, validates bounds/rates/state transitions, applies the command and publishes accepted state.

A future WebSocket envelope should include:

- protocol version;
- message ID and message type;
- session, world and instance context;
- sequence number / idempotency key where required;
- typed payload and server acknowledgement/error.

Movement, interaction, object edits and other shared-state changes must be server validated. Clients may predict local presentation, but may not decide final shared transforms, ownership, balances, rewards, purchase completion or permission changes.

Interest management is scoped by world, instance, region/spatial cell, visibility/proximity, subscription and permissions. Never broadcast every world entity to every connected user.

SL session/network state, InRealm world coordinates and UVW runtime coordinates remain distinct. A Viewer adapter may translate presentation and user intent, but it must not write InRealm world coordinates into SL's authoritative position state or fabricate SL network messages.

## 9. Persistence, consistency and audit

- PostgreSQL is the durable source of truth for users, external identity associations, worlds, ownership, memberships, capabilities, durable content metadata and financial ledgers.
- Redis, if introduced, is for ephemeral presence, connection coordination, rate limits and cache—not durable ownership or balances.
- S3-compatible object storage holds authorized binary assets; PostgreSQL stores metadata and references.
- Durable operations must not be acknowledged until their required database transaction commits.
- Runtime transient state may be checkpointed rather than written on every frame; checkpoint frequency and crash recovery semantics must be specified.
- Ownership transfers, role/grant changes, moderation, world publication and financial changes require audit records.
- Economy should use an append-only or otherwise auditable ledger model; balances must not be accepted from client requests.

## 10. Commercial operations and economy

Commerce is a separate product domain, not a Viewer feature. It may eventually include listings, orders, subscriptions, creator payouts, fees and payment-provider integration.

Before enabling real payments, define currency representation, ledger invariants, idempotency, refunds, chargebacks, tax/compliance requirements, fraud controls and operational reconciliation. Do not store floating-point monetary values or trust client-provided prices/balances.

## 11. Privacy, moderation and safety

The backend must support user-controlled account linking, privacy settings, block/report workflows, moderation actions and administrative audit. Do not expose private presence, social graph, account-link metadata or private world content through public endpoints.

Logs and metrics must not contain passwords, tokens, payment credentials, private message bodies or unnecessary personal data.

## 12. Delivery sequence

1. Finish production identity and account lifecycle.
2. Implement explicit authorization/capability evaluation and Resident/Commercial policy profiles.
3. Add ownership transfer, world membership, invitations and world-entry sessions.
4. Add instance lifecycle, presence leases and reconnect behavior.
5. Add authoritative entities, commands, interaction contracts and durable object state.
6. Add WebSocket replication, AOI/interest management and multi-client tests.
7. Add native asset catalog and creator workflows.
8. Add social/groups/events and moderation.
9. Add economy/commerce only after ledger, compliance and reconciliation design.
10. Add operational scaling, backup/restore, runtime placement and disaster recovery.

Each milestone is complete only when implementation, tests, documentation and operational behavior agree.

## 13. Migration provenance and exclusions

Migrated from the backend/product portions of:

- `SL-Miniature-Viewer/docs/CORE_DEVELOPMENT_BLUEPRINT.md`
- `SL-Miniature-Viewer/docs/OTHERLIFE_UVW_STRATEGIC_POSITIONING.md`
- `SL-Miniature-Viewer/docs/ARCHITECTURE.md`

Viewer-specific rendering hooks, C++ source investigation, input routing, HUD behavior, Avatar drawable transforms, SL render pools and build instructions remain in the Viewer repository. They are not backend code and must not be copied into InRealm. The source documents remain in their original repository as historical/planning references; this migration establishes InRealm as the canonical home for backend requirements.
