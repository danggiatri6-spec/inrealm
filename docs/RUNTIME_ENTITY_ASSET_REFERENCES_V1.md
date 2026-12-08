# Runtime Entity Scene-Package Asset References v1

This contract is shared by the InRealm Runtime and the SL Hybrid Viewer.

## Canonical URI

A GLTF entity must reference an immutable asset inside a published scene package in the same world:

`inrealm://worlds/{worldUUID}/packages/{packageUUID}/{version}/assets/{relativePath}`

Example:

`inrealm://worlds/11111111-1111-4111-8111-111111111111/packages/22222222-2222-4222-8222-222222222222/v1/assets/furniture/chair.glb`

The URI is an identifier, not a network location and not a credential. It must not contain a host selected by a publisher, query, fragment, userinfo, port, percent-encoded path, backslash, empty path segment, or dot segment. The world UUID must match the world that owns the entity. Package UUIDs are canonical UUIDs. Version and each relative path segment are restricted to ASCII letters, digits, dot, underscore, hyphen, and plus; dot and dot-dot segments are forbidden.

Runtime rejects arbitrary HTTPS asset URLs for authoritative `gltf_instance` entities. Primitive entities accept only the Viewer-supported shapes: box, cube (legacy alias), sphere, cylinder, cone, and torus.

## Authorization and delivery

1. Runtime stores the canonical package URI in `components.asset_uri`.
2. Viewer parses the world, package, version, and relative asset path. It does not fetch the URI directly.
3. Viewer requests a fresh authenticated scene download grant for that referenced package using the existing `POST /api/v1/worlds/{worldID}/scenes/{packageID}/download-grants` endpoint.
4. Runtime re-evaluates current world visibility and package entitlement. The returned grant remains scoped to the exact user, world, package, immutable version, manifest digest, and `scene-package:read` scope.
5. Viewer sends the grant only to the deployment-configured Scene Origin. It resolves the relative path against the origin's fixed package route; it never derives a hostname from the entity URI.
6. Scene Origin verifies the grant and serves only assets declared by that package version's verified manifest. The Viewer verifies the declared SHA-256 before loading the GLTF into the existing Viewer asset pipeline.

The Scene Origin grant is package-scoped, so the Viewer may reuse a still-valid grant for multiple entities referencing the same package/version. It must request a new grant after expiry and must not treat a cached asset as authorization.

## Explicit non-goals

- No arbitrary HTTPS fetching from entity payloads.
- No forwarding InRealm session/access tokens to Scene Origin.
- No permission implied by knowing an `inrealm://` URI.
- No cross-world package references in v1.
- No new asset-level grant endpoint in v1; package entitlement and manifest membership remain authoritative.
