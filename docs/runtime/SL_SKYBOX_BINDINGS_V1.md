# SL Skybox → InRealm binding API v1

A Skybox binding maps one SL object identity and one three-dimensional region-local volume to a published InRealm scene package and room.

## Identity and coordinate contract

- `grid_id`: stable grid key such as `agni` or `aditi`.
- `region_id`: SL region UUID.
- `region_handle`: SL region handle; both region UUID and handle must match.
- `skybox_id`: SL rezzer/skybox object UUID.
- Bounds are region-local metres. X/Y must lie within the 256m region; Z is the SL region elevation. Bounds are half-open: min inclusive, max exclusive.
- A binding selects one published `scene_package_id` and one `room_key`.

## Register

`POST /api/v1/worlds/{worldID}/skyboxes`

Requires an InRealm bearer token belonging to the world owner or an admin. The world must be active and the scene package must be published in that same world.

```json
{
  "skybox_id": "123e4567-e89b-42d3-a456-426614174002",
  "scene_package_id": "published-scene-package-uuid",
  "room_key": "tenant-home",
  "grid_id": "agni",
  "region_id": "123e4567-e89b-42d3-a456-426614174001",
  "region_handle": 1099511627776,
  "min_x": 120, "min_y": 120, "min_z": 280,
  "max_x": 136, "max_y": 136, "max_z": 320
}
```

A grid + Skybox object UUID is unique. To relocate or retarget a Skybox, remove the old binding and register it again. Only owner/admin can register or remove a binding.

## Resolve

`GET /api/v1/skyboxes/resolve?grid_id=agni&region_id={uuid}&region_handle={integer}&x={x}&y={y}&z={z}`

Requires an InRealm bearer token. The service matches the exact grid and region identity plus the 3D bounds, then verifies current world visibility/membership and scene-package entitlement for the authenticated user. A private world is not disclosed to unrelated users. If two active bindings overlap at the supplied point, the API returns `409 ambiguous_skybox` and does not choose one.

A successful response includes the binding, world ID, published scene package ID and room key. The Viewer then uses its existing Runtime enter/download-grant protocol. This endpoint does not create a Runtime session.

## Lifecycle and security

- Removing a binding does not delete the world or scene package.
- Suspended/inactive worlds and unpublished packages cannot be registered or resolved.
- Scene entitlement is rechecked at resolve time; Runtime entry and download grants continue to enforce their own authorization.
- The SL object UUID and region metadata are identifiers, not proof of ownership. Registration is protected by the authenticated InRealm world owner/admin principal.
- The Rezzer/tenant provisioning workflow must call the registration endpoint after it has the authorized InRealm credential. The Viewer must never trust world/package IDs supplied only by an SL object or local setting.
