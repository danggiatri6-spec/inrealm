# SL Cache Bridge v1 — Local Import and InRealm Cache

Status: Draft implementation contract  
Owner: InRealm backend contract; Viewer implementation remains in `sl-hybrid-viewer`.

## 1. Goal

When a resident crosses from Second Life into an InRealm scene, the SL Hybrid Viewer should be able to reuse resources that it has already downloaded into the current user's local SL cache. The bridge must avoid a second download when a compatible local resource is available, and must not require a Linden Lab API, service credential, or server-side SL asset fetch.

This is a cache bridge, not an SL asset-server proxy and not a blanket permission grant.

## 2. Product behavior

1. The Viewer identifies the current user's worn appearance and the resources actually needed to render it.
2. The Viewer checks the local SL cache for each referenced resource.
3. A resource is eligible for local reuse only when it is present, complete, integrity-checked, and its use is permitted by the applicable asset rights.
4. The bridge creates an InRealm cache entry keyed by content hash plus representation/decoder version. It does not mutate or delete the original SL cache entry.
5. The InRealm renderer resolves the entry from the local InRealm cache. Missing, unsupported, or ineligible resources use a documented fallback; they must not silently become blank or be fetched from an arbitrary host.
6. The Avatar Presence protocol carries appearance descriptors and stable resource references, never raw SL session credentials or cache filesystem paths.

## 3. Two distinct cache scopes

### 3.1 Private local cache (V1 P0)

- Per-device, per-user cache.
- Stores imported or transcoded copies of eligible resources.
- Content-addressed by SHA-256 and namespaced by representation version.
- Atomic write: stage to a temporary file, verify size/hash/type, then promote.
- A cache hit never bypasses the current user's authorization or asset-use policy.
- Cache eviction is local and must not affect the original SL cache.

### 3.2 Shared InRealm cache (later milestone)

A user's local cache is not automatically a distribution source. Sharing to co-users requires an explicit shareable asset grant derived from the relevant asset permissions or a separately granted license.

- The owner/client may act as a cache provider only for assets marked shareable.
- Co-users receive scoped, expiring read grants, not filesystem paths or the owner's session token.
- The server stores asset metadata, grant state, hashes, sizes, and provider availability; binary delivery can be peer-to-peer or through configured object storage.
- The server must not infer redistribution rights from the fact that an asset was downloaded, cached, worn, or visible.
- Revocation stops future grants and new downloads; already downloaded local copies are handled under the applicable license and product policy.

## 4. Resource classes and initial support

| Resource | V1 local handling | Notes |
|---|---|---|
| User's worn skin textures | Reuse/transcode when locally present and eligible | Do not assume every baked texture is independently available |
| Body shape parameters | Convert to a normalized appearance descriptor | Keep viewer-specific decoding in the Viewer |
| Hair, clothing, attachments | Reuse only when source data and permissions allow | Preserve attachment point and transform metadata |
| Materials and textures | Convert to InRealm material representation | Preserve source hash and converter version |
| Animation state | Synchronize semantic state/pose identifiers | Do not treat animation state as an asset download grant |
| Other residents' assets | No automatic import | Require an explicit shareable grant |

V1 does not promise perfect visual parity for every SL wearable. Missing source assets, baked-only data, unsupported formats, no-copy/no-transfer restrictions, or unavailable conversion paths must produce a clear partial-appearance result and diagnostics.

## 5. Identity and synchronization

- InRealm user identity comes only from the authenticated InRealm session.
- An SL avatar UUID may be stored as a linked external identity only through an explicit account-linking flow; it is not an InRealm bearer token.
- The local cache index is device-local and must not contain credentials.
- Avatar Presence publishes an appearance revision and a list of opaque, authorized InRealm asset references. It does not publish SL cache paths, raw inventory data, or private asset-server URLs.
- Other clients render only resources for which they have a valid InRealm asset grant or an explicitly supported local-only representation.

## 6. Security and rights boundaries

- No Linden Lab API or official service authorization is required for local cache inspection by the user's own Viewer.
- This does not waive SL asset permissions, creator rights, licenses, or contractual restrictions.
- Do not upload or peer-share a resource merely because it exists in the local cache.
- Do not bypass no-copy/no-transfer restrictions, decrypt protected content, scrape another user's cache, or request assets the current user cannot access.
- Never send SL credentials, cookies, capability URLs, session IDs, or cache paths to InRealm.
- Enforce maximum asset size, allowed media types, path normalization, hash verification, decompression limits, and atomic cache promotion.
- The InRealm backend remains authoritative for account identity, sharing grants, and access revocation.

## 7. Repository boundary

### `sl-hybrid-viewer`

Owns:
- SL cache reader and local cache inventory;
- wearable/attachment resolution from the current Viewer state;
- format decoding and conversion;
- private local InRealm cache storage;
- Avatar renderer integration and fallback diagnostics.

### `inrealm`

Owns:
- versioned asset reference and manifest contract;
- authenticated asset-share grants for explicitly shareable resources;
- provider/co-user authorization and revocation;
- shared-cache metadata, integrity and quota policy;
- Avatar Presence references and entitlement checks.

Do not move C++ Viewer code into this repository. Do not make the Viewer or SL services the source of truth for InRealm identity, permissions, or shared-world state.

## 8. Delivery milestones

### P0 — Local-only appearance cache bridge

- Define a Viewer-side cache adapter interface.
- Import only the current user's worn appearance dependencies.
- Add content-addressed local InRealm cache with atomic promotion and converter-version namespace.
- Add an appearance manifest containing resource hashes, media types, attachment points, and partial/fallback diagnostics.
- Keep imported bytes on the user's device; no server upload and no cross-user sharing in P0.
- Verify that entering/exiting InRealm does not modify or invalidate the original SL cache.

### P1 — Authorized shared cache

- Add backend asset registration and share-grant APIs.
- Add owner-provider discovery and bounded chunk transfer.
- Verify every chunk and completed object against SHA-256.
- Require explicit shareable rights and per-recipient authorization.
- Add revocation, expiry, quotas, abuse controls, and audit events.
- Do not make the server a general-purpose SL asset mirror.

### P2 — Avatar Presence integration

- Publish appearance revision and authorized resource references.
- Resolve resources independently on each recipient client.
- Render SL-origin and InRealm-native avatars in the same scene.
- Keep transform, pose, animation, and resource synchronization separate.

## 9. Acceptance criteria

P0 is complete only when:
1. An SL user enters InRealm and the Viewer reuses eligible locally cached skin/hair/clothing/attachment resources without re-fetching them from SL.
2. The imported cache survives Viewer restart and is invalidated safely when its source hash or converter version changes.
3. Corrupt, incomplete, oversized, unsupported, or ineligible assets are rejected without partial cache promotion.
4. The original SL cache remains unchanged.
5. No SL credential, session token, cache path, or private URL appears in backend requests or logs.
6. Automated tests cover cache hit/miss, hash mismatch, interrupted writes, converter-version changes, unsupported assets, and permission-denied resources.

P1 is complete only when a second authorized user can receive a shareable asset from its owner/provider using scoped grants and verified chunks, while a non-authorized user is denied.

## 10. Explicit non-goals

- No Linden Lab service integration or official authorization dependency.
- No unrestricted export, upload, or redistribution of SL inventory.
- No assumption that every SL asset is present in cache or technically reconstructible.
- No server-side parsing of SL private inventory/cache formats.
- No replacement of the existing immutable Scene Package delivery pipeline; this bridge handles user appearance and explicitly shared runtime assets, while published Scene Packages remain the delivery format for scene content.
