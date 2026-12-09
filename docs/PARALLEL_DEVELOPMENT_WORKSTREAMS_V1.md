# Parallel Development Workstreams V1

## 0. Repository audit snapshot (2026-12-09)

The following work already exists in the repositories and must not be reimplemented blindly:

| Area | Verified existing implementation | Current gap / next work |
|---|---|---|
| Viewer input isolation (A) | `HybridWorldInputRouter` handles movement keys; `LLViewerInput::scanKey` blocks a denylist of Agent-mutating bindings while HybridWorld is active. | Audit key-up, controller/gamepad, mouse-look, direct Agent updates and all movement packet paths; add regression coverage before changing core routing. |
| Identity/session (B) | Username/password and provider-neutral identity/session packages exist; SQL sessions persist token digests and support revocation/session management. | Compare endpoints and refresh/reconnect behavior with Viewer Integration v1; close only tested gaps. |
| Runtime presence (B) | World sessions, short-lived single-use WebSocket tickets, protocol v1, lease renewal, presence events and Avatar state envelopes exist in `internal/world/runtime_presence.go`. | Verify two-client behavior, expiry/reconnect, sequence validation and authoritative movement against World Runtime v1; do not build a second presence service. |
| Scene source projects (D) | Draft PR #45 `feat/creator-scene-save-as-v1` adds authenticated source-project create/list/read, immutable Save revisions, optimistic concurrency and Save As. Its PR CI was reported green. | PR #45 is still open/draft and not in `main`. Review/integrate only through the normal PR process; next missing product work is Creator UI, asset library and target build/export, not another Save As API. |
| Scene Pack delivery (D) | Published immutable packages, upload sessions/quarantine, local ingestion, digest validation and short-lived download grants/private origin exist. | Prove source project → deterministic build → validated Pack → Viewer download/load. The visual editor and full export pipeline are not complete. |
| Avatar bridge (C) | Presence already carries an Avatar presentation reference/state; Viewer has a presentation adapter/proxy foundation. | Specify and test provider-neutral descriptor, authorized asset resolution and fallback. No broad SL cache upload/transfer without an ADR. |

**Important branch status:** PR #45 is an independent, unmerged Draft PR. This audit does not merge it or copy its implementation into `main`. PR #49 (this plan) is documentation only.

**Status:** Execution plan  
**Canonical backend repository:** `danggiatri6-spec/inrealm`  
**Viewer integration branch:** `integration/hybridworld-single-line` in `danggiatri6-spec/sl-hybrid-viewer`  
**Purpose:** Enable parallel implementation without conflicting edits or duplicating domain ownership.

This document is an execution plan, not a claim that the listed work is already implemented. Existing API and runtime contracts remain authoritative; this plan assigns work and defines integration gates.

## 1. Non-negotiable architecture boundaries

1. InRealm owns platform identity, worlds, scenes, sessions, presence, authoritative runtime state, permissions, assets and durable content.
2. The Viewer owns presentation, local input sampling/prediction, rendering, local cache and transport-client behavior. It is not authoritative for shared world state.
3. SL is an optional compatibility connection. SL parcel dimensions, parcel ownership, parcel center and SL region coordinates must never be prerequisites for InRealm entry or realm-local movement.
4. InRealm world coordinates are independent of SL coordinates. Conversion is permitted only inside an explicit SL presentation/compatibility adapter.
5. Luau is the native scripting direction. LSL is a compatibility adapter; it must not become a hard dependency of the InRealm core.
6. UVW reusable technology must remain separate from InRealm product policy and SL-specific compatibility.
7. Do not introduce microservices, Kubernetes, Kafka or other new infrastructure for this first execution slice. Keep the backend a modular Go monolith.
8. Existing contracts take precedence: `docs/ARCHITECTURE.md`, `docs/VIEWER_INTEGRATION_V1.md`, `docs/contracts/WORLD_RUNTIME_V1.md`, `docs/SCENE_DELIVERY_V1.md` and `docs/DEVELOPMENT_TECHNICAL_CONSTRAINTS_V1.md`.

## 2. Workstream ownership

### A — Viewer realm-local locomotion and SL isolation

**Repository:** `sl-hybrid-viewer`  
**Primary ownership:**
- `indra/newview/hybridworld/hybridworld_character_controller.*`
- `indra/newview/hybridworld/hybridworld_state.*`
- `indra/newview/hybridworld/hybridworld_space_transform.h`
- narrowly scoped input/Agent integration in `llviewerinput.cpp`, `llagent.cpp` and `llappviewer.cpp`

**Tasks:**
1. Trace every keyboard, mouse, fly, jump and camera input path while HybridWorld is active.
2. Ensure realm-local movement updates only the HybridWorld character controller and its realm-local transform.
3. Prevent SL Agent movement/fly packets from being emitted for realm-local movement.
4. Make SL anchor optional for standalone InRealm entry. When absent, never synthesize or forward an SL pose from realm-local coordinates.
5. Keep the SL anchor only for explicitly requested SL presentation/compatibility operations.
6. Region change, parcel change, parcel size and parcel ownership must not eject or block a realm-local session.
7. Keep exit-to-SL behavior explicit and restore native SL controls without stale input state.

**Acceptance:**
- Entering a valid InRealm scene does not require an SL parcel context or 4m x 4m parcel.
- WASD/fly changes realm-local coordinates only; packet/log instrumentation confirms no SL movement update is emitted for those inputs.
- Realm-local spawn and movement work with no SL anchor.
- Returning to SL restores normal movement.
- Controller and transform unit/regression tests pass.

**Do not modify:** backend schemas, authentication, scene package format or Avatar cache policy.

### B — Backend identity, session, presence and realtime

**Repository:** `inrealm`  
**Primary ownership:**
- `internal/identity/**`
- `internal/authorization/**`
- session/presence/realtime packages under `internal/**` (create a package only where the existing architecture calls for it)
- API and WebSocket handlers for identity/session/presence

**Tasks:**
1. Stabilize username/password account flow already selected for the initial self-hosted/dev workflow; do not add unnecessary account-verification complexity to the first local milestone.
2. Preserve a provider-neutral identity model so SL/OIDC login can be added without making SL identity the platform primary key.
3. Implement authenticated session create/refresh/leave and world entry authorization according to the existing v1 contract.
4. Implement presence leases, heartbeat expiry, reconnect and session cleanup.
5. Ensure WebSocket tickets are short-lived, single-use and bound server-side to the authenticated user/session/instance.
6. Add protocol version validation, sequence handling, bounded payloads and rate limits.
7. Keep authoritative movement/session state server-side; clients send input/state proposals, not trusted identity or ownership.

**Acceptance:**
- Automated tests cover successful and rejected login, invalid credentials, expired sessions, duplicate/expired tickets, heartbeat expiry, reconnect and leave.
- Two independent clients can join the same instance and receive presence events.
- No secret or token is logged.
- Existing HTTP/WebSocket v1 contract tests pass.

**Do not modify:** Viewer C++ files, scene pack binary format or terrain editor behavior.

### C — Avatar presentation and appearance bridge

**Repository:** `sl-hybrid-viewer` for client implementation; backend changes only through a separately reviewed contract change.  
**Primary ownership:**
- new isolated Avatar bridge/adapter files under `indra/newview/hybridworld/avatar/` (or the existing equivalent after checking the tree)
- remote Avatar presentation/proxy code
- Avatar-specific tests and documentation

**Tasks:**
1. Audit current local and remote Avatar rendering paths and identify the smallest presentation interface.
2. Define a provider-neutral `AvatarDescriptor` and runtime `AvatarState`; keep identity, appearance assets and per-frame pose separate.
3. Preserve the existing remote proxy as a fallback while the full appearance path is incomplete.
4. Prototype authorized local-cache reuse without transferring SL inventory ownership or publishing private assets.
5. Before parsing, uploading or persisting any SL cache data on the InRealm server, write an ADR covering authorization, asset provenance, privacy, cache lifetime, revocation, format/version handling and licensing constraints. Do not silently contradict `VIEWER_INTEGRATION_V1.md`.
6. Replicate only the minimum appearance descriptor and motion state required for other users to render the Avatar; binary asset delivery must use a separate authorized asset path.
7. Add graceful fallback when an asset is unavailable, unsupported or revoked.

**Acceptance:**
- Two users in one instance see stable remote Avatar identity and motion.
- Unsupported or unavailable appearance data falls back to a proxy without breaking the session.
- No private SL inventory or asset is uploaded or shared without explicit authorization and a reviewed data-flow design.
- Avatar presentation code has no dependency on SL parcel geometry or SL world coordinates.

**Do not modify:** locomotion/input ownership or backend authentication implementation.

### D — Scene authoring, Save As and Pack delivery

**Repository:** `inrealm`  
**Primary ownership:**
- `internal/scenedelivery/**`
- `internal/world/**` for scene/world domain operations, coordinated with B where session authorization is involved
- `internal/terrain/**`
- scene/pack API, manifest and validation tests

**Tasks:**
1. Deliver the smallest usable creator loop: create a Scene, save it, reopen it, edit it and Save As a separate Scene.
2. Define immutable Scene versions and stable IDs. Save As creates a new Scene identity/version lineage; it must not mutate the source Scene.
3. Package the scene manifest, object/entity definitions, terrain data, scripts, material references and asset hashes.
4. Validate package paths, sizes, hashes, resource limits and referenced assets before accepting or activating a Pack.
5. Keep scene content and deployment/hosting entitlement separate. Do not block free/local creation on commercial billing implementation.
6. Expose the existing viewer-compatible package download/grant contract; do not invent a second scene download protocol.
7. Provide round-trip tests: create → save → Save As → export Pack → validate/import → load.

**Acceptance:**
- A developer can create a Scene and save it as a Pack using the documented local/dev workflow.
- Save As leaves the source unchanged.
- Pack manifests are deterministic and every referenced asset is hash-verified.
- Invalid, oversized or path-traversal packages are rejected.
- A Viewer can load the validated package through the existing scene delivery contract.

**Do not modify:** identity/session internals owned by B or Viewer input/Agent files owned by A.

## 3. Shared contract ownership

| Contract | Owner | Consumers | Change rule |
|---|---|---|---|
| Identity and session | B | A, C, D | Backend owns schema; consumers use generated/documented DTOs |
| Realm-local transform and locomotion | A | B, C | Coordinates are InRealm-native; SL conversion stays in Viewer adapter |
| Avatar descriptor/state | C | B, A | Versioned contract; no SL private asset payload by default |
| Scene manifest and immutable version | D | A, B | Backend owns schema and validation |
| Scene Pack and download grant | D | A | Reuse Scene Delivery v1; version breaking changes |
| Realtime envelope and sequencing | B | A, C | Reuse Viewer Integration v1 / World Runtime v1 |

Do not create competing names or duplicate representations for the same concept. Before changing a shared contract, update its canonical document and add compatibility tests.

## 4. File ownership and collision rules

- A and C may both work in the Viewer repository, but they must not edit the same file in the same work cycle.
- A owns input, Agent, locomotion and space-transform integration files.
- C owns new Avatar adapter/presentation files and Avatar-only tests. Changes to shared Viewer bootstrap files require an explicit handoff from A.
- B owns identity, authorization, session and realtime backend packages.
- D owns scene delivery, world content and terrain packages.
- If B and D need a shared API/router or database migration file, one workstream proposes the change and the other reviews it; never perform concurrent writes to that file.
- No workstream may reformat or mass-edit files outside its ownership.
- Every workstream must publish a short handoff: files changed, public interfaces changed, tests run, unresolved issues and next dependency.

## 5. Integration cadence

1. Start with a contract checkpoint. Reuse current v1 documents and record only genuine gaps.
2. Workstreams B and D can proceed in parallel in the InRealm repository because their primary package ownership is separate.
3. Workstreams A and C can proceed in parallel only after agreeing the Avatar/locomotion boundary; keep their file ownership disjoint.
4. Integrate backend changes behind tests before wiring Viewer behavior to them.
5. Integrate Viewer changes in small commits on the existing integration line; do not create a second long-lived Viewer integration branch.
6. Run backend tests after every B/D integration and standalone HybridWorld tests after every A/C integration.
7. Run the full Windows Viewer build and CI after any change touching shared Viewer integration, CMake, input, Agent or application bootstrap.
8. Keep the existing PR open and unmerged until the acceptance gates below are met.

## 6. First execution sprint

### Sprint goal

Complete one vertical slice: authenticate → enter a validated Scene Pack → spawn in realm-local coordinates → move without SL movement packets → persist/recover Scene content → observe another session.

### Parallel task order

| Order | Workstream | First deliverable | Blocking dependency |
|---|---|---|---|
| 1 | A | Input-path audit and SL movement isolation patch | Existing HybridWorld controller |
| 1 | B | Session/presence test matrix and backend gap list | Existing v1 API contract |
| 1 | D | Create/save/Save As/Pack round-trip gap list and first implementation | Existing Scene Delivery v1 |
| 2 | C | Avatar descriptor/state proposal and current proxy audit | Realtime envelope from B |
| 3 | A + B | Two-client realm-local movement and presence integration | A/B first deliverables |
| 3 | D + A | Validated Pack selection and Viewer scene load | D Pack output |
| 4 | C + B | Remote Avatar state and fallback presentation | Avatar contract approved |

The gap lists are short, time-boxed audits, not substitutes for implementation. After the first review, each workstream should move directly into its first code change.

## 7. Definition of Done for every workstream

A task is complete only when:
- implementation exists and is wired into the real execution path;
- success, failure and boundary cases are covered by automated tests;
- public contracts and docs match the implementation;
- authorization, privacy and resource limits are tested where relevant;
- build/test results are reported with exact commands or CI run links;
- unimplemented follow-ups are listed honestly;
- the work is integrated without merging the overall Viewer PR or declaring a release prematurely.

## 8. Current known risks

1. The current Viewer entry path still has SL anchor/space-transform coupling beyond parcel lookup. Removing parcel checks alone does not establish standalone InRealm entry.
2. HybridWorld input may still reach SL movement/fly paths through input scanning or Agent update code even if one key handler is intercepted.
3. The current remote Avatar representation is a placeholder; full SL appearance continuity is not yet implemented.
4. The current Viewer scene authoring workflow and conflict-recovery UX are incomplete.
5. Avatar cache bridging has privacy, authorization and asset-provenance implications and requires an explicit ADR before server-side transfer or persistence.
6. CI/build failures must be resolved as engineering blockers; do not stack additional Viewer changes on top of an unverified broken baseline.

## 9. Immediate next actions

1. A: inspect and document every active HybridWorld input path, then patch the smallest isolated SL movement leak.
2. B: compare the existing identity/session/presence implementation and tests against the v1 contract; focus on uncovered reconnect, lease-expiry and two-client cases rather than rebuilding these packages.
3. D: review the existing unmerged PR #45 implementation for source-project create/Save/Save As and Scene claim/deployment flows; then prioritize Creator UI and source-project-to-Pack build/export gaps. Do not duplicate Save As APIs.
4. C: audit the remote Avatar proxy and propose the provider-neutral descriptor/state contract; do not begin broad SL cache transfer.
5. Integration owner: check the current Viewer CI baseline before accepting further C++ changes.
