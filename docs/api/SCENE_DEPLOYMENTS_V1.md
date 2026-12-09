# Customer Scene Deployments — v1

**Status:** Backend management and SL position-resolution slice. Hybrid Viewer activation and asset-delivery authorization remain separate integration work.

## Why deployments are separate from creator Worlds

A Scene Package remains owned by its creator and immutable. A customer purchase grants a license to that exact package version; it does not transfer the creator's World or make the customer a member of it.

A deployment therefore has two independent identities:

- **Target World:** the customer's own InRealm World. Runtime tenancy, room membership and privacy belong here.
- **Source Package:** the creator's published immutable Scene Package. Its content and license remain attached to the creator's World.

The deployment record connects the two without copying GLB or texture binaries and without granting access to the creator's private World.

## Customer flow

1. Claim a Scene purchase key. This creates a purchase entitlement for the exact published package.
2. Create or choose a target World owned/administered by the customer.
3. Create a deployment selecting the source package, target World, SL Grid, Region UUID/handle and region-local 3D bounds.
4. The server generates a unique runtime room key per deployment, preventing different customers who bought the same package from accidentally joining the same room instance.
5. The customer can list, update coordinates/height, suspend, resume or delete their deployments. Updates use optimistic revision control.
6. Hybrid Viewer resolves the current SL position to the customer's deployment and activates its target World. Viewer activation and deployment-specific package download grants are the next integration slice.

## API

- `POST /api/v1/me/scene-deployments` — create a deployment. Requires target World owner/admin rights. The source-package creator can deploy their own package; other users need an active package license, or a `world_access` package in a source World visible to them.
- `GET /api/v1/me/scene-deployments` — list deployments owned by the authenticated user.
- `PATCH /api/v1/me/scene-deployments/{deploymentID}` — edit Grid/Region/XYZ bounds, Skybox ID, name or active/suspended status with `expected_revision`.
- `DELETE /api/v1/me/scene-deployments/{deploymentID}` — delete only the caller's deployment.
- `GET /api/v1/scene-deployments/resolve` — resolve an authenticated user's current SL Grid/Region/XYZ position. A private target World is visible only to its owner/members; a public target World may be resolved by other users.
- Region X/Y bounds are constrained to the SL 256m region; Z is a scene-specific height interval. Maximum X/Y bounds are exclusive.
- Overlapping deployments fail closed with `409`; the backend never chooses one arbitrarily.

## Runtime activation and visitor package delivery

The deployment-aware runtime slice is implemented by migration 025 and two authenticated endpoints:

- `POST /api/v1/scene-deployments/{deploymentID}/enter` — validates that the caller can access the customer Target World, that the deployment is active, that the creator Source Package remains published, and that the deployment owner still has a valid source-package license. It creates/reuses a runtime instance in the Target World using the server-generated deployment room key, creates the caller's normal leased runtime session, and returns a short-lived deployment-scoped download grant.
- `POST /api/v1/scene-deployments/{deploymentID}/download-grants` — refreshes the five-minute visitor grant while the same access checks still pass.

Runtime tenancy is now explicitly separate from content ownership: `world_instances.world_id` is the customer Target World, while `world_instances.scene_package_id` references the creator's immutable Source Package. The nullable `deployment_id` composite foreign key binds the exact deployment, source package and target world. Ordinary non-deployment runtime instances continue to use the original same-world package authorization path.

Deployment grants carry signed `deployment_id` and `target_world_id` claims in addition to the source-world/package/version/digest scope. The private Scene Origin's online registry check revalidates deployment status, target-world visibility/membership, source-world/package publication and the deployment owner's current license. A visitor does not need a purchase entitlement and receives no membership in the creator's source World. Grants are persisted by opaque token ID only and remain short-lived.

The existing origin URL path continues to use the source World and source Package IDs. The deployment identifiers are additional signed authorization scope, not alternate asset paths.

## Billing and rights boundaries

- Purchase entitlement is separate from deployment hosting.
- Deployment monthly rent and resource metering are not implemented by this slice.
- A package license must be active when a deployment is created. Entitlement-gated deployments stop resolving if the deployer's license is revoked or expires.
- Existing SL assets are not copied, scraped or converted without an authorized rights path.
- The SL location fields are currently supplied by the authenticated management API. Before public rollout, a Rezzer/pod pairing proof must verify the caller controls the SL object/parcel; client-supplied coordinates alone are not a sufficient anti-hijack control.

## Not yet implemented

- Hybrid Viewer automatic activation using the resolved deployment.
- Deployment-specific signed download grants for visitors, separate from purchase entitlement.
- Rezzer/pod ownership challenge and parcel-owner verification.
- InRealm Prim/resource metering, free-tier price bands, recurring billing, invoices and payment webhooks.
