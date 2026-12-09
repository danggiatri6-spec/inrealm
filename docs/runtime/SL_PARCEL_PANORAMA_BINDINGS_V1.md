# SL Parcel → InRealm Panorama Binding API v1

This API binds one SL parcel identity to a published InRealm Scene Package for presentation-only panorama rendering in the SL Viewer. It is separate from the existing 3D Skybox volume binding API; the latter remains supported.

## Parcel identity

The binding key is the tuple:

- `grid_id`: stable grid key such as `agni`.
- `region_id`: SL region UUID.
- `region_handle`: region handle; both region values must match.
- `parcel_id`: UUID returned by LSL `llGetParcelDetails(position, [PARCEL_DETAILS_ID])`.

Parcel name, owner, area and bounds are not identity keys. Subdivision or joining land changes parcel UUID; a newly created parcel therefore needs a new binding. Do not automatically transfer a binding based on parcel name or owner.

## Register

`PUT /api/v1/worlds/{worldID}/parcels/{parcelID}/panorama-binding`

Requires an InRealm bearer token belonging to the world owner or an admin. The world must be active and the selected package must be published in that world.

Request body:

```json
{
  "scene_package_id": "published-scene-package-uuid",
  "room_key": "parcel-home",
  "grid_id": "agni",
  "region_id": "region-uuid",
  "region_handle": 1099511627776
}
```

A grid + region UUID + region handle + parcel UUID tuple is unique. A duplicate returns `409 parcel_binding_conflict`. Remove the previous binding before re-registering or use a newly generated parcel UUID after a split/join.

## Resolve

`GET /api/v1/parcels/panorama/resolve?grid_id=agni&region_id={uuid}&region_handle={integer}&parcel_id={uuid}`

Requires an authenticated InRealm Viewer session. The backend matches the full parcel identity and rechecks world visibility/membership and Scene Package entitlement for the authenticated user. Unrelated users receive a non-disclosing `404`.

The response identifies the authorized world, published Scene Package, room and binding revision. The Viewer must then obtain the asset through the existing scoped Scene Download Grant/private-origin flow. This endpoint does not return storage paths or private origin credentials, does not create an InRealm Avatar/runtime session, and does not grant access based on an LSL Gateway presence report.

## Remove

`DELETE /api/v1/worlds/{worldID}/parcels/panorama-bindings/{bindingID}`

Requires world owner/admin authorization.

## Authority boundary

- Avatar position, rotation, movement, physics, animation, appearance, wearables, attachments, inventory and simulator updates remain exclusively SL-authoritative.
- This binding only selects a visual panorama package. It does not alter SL parcel/region state or SL object physics.
- Gateway reports may be used for presence/lifecycle telemetry only; they are never authorization evidence.
- Existing 3D Skybox volume bindings remain backward compatible.
