# Private Scene Origin — Local Filesystem Adapter v1

Status: implementation in Draft PR. This is a first byte-serving adapter for a trusted local filesystem volume, not yet a production CDN/object-storage integration.

## Process boundary

Run `cmd/scene-origin` as a separate service from the InRealm API. It has no database connection and no InRealm private signing key. It receives only the Ed25519 public key and a read-only view of the scene package storage root.

Required environment:
- `INREALM_SCENE_STORAGE_ROOT`: package root directory.
- `INREALM_SCENE_GRANT_PUBLIC_KEY`: base64 Ed25519 public key corresponding to InRealm's private signing key.
- `INREALM_SCENE_ORIGIN_ADDR`: optional listener address, default `:8090`.

The service must be placed behind HTTPS termination. Do not expose its plain HTTP listener to untrusted networks. Restrict network access to expected Viewer deployments and operational systems. The storage root and all parent directories must be writable only by trusted package-ingestion/deployment processes; the origin itself needs read-only access.

## Immutable storage layout

The current filesystem adapter resolves only server-derived paths:

```text
<root>/
  <world-uuid>/
    <package-uuid>/
      <version>/
        scene_manifest.json
        scene/
          main.glb
        collision/
          boxes.csv
        terrain/
          height.csv
```

The path is derived from validated signed claims plus a manifest-declared, normalized relative asset path. The client cannot choose a filesystem root or arbitrary object key. Package directories and files must be immutable after publication. The origin rejects symlinks that resolve outside the configured storage root or package directory.

## Routes

- `GET /v1/worlds/{worldID}/packages/{packageID}/{version}/manifest`
- `GET /v1/worlds/{worldID}/packages/{packageID}/{version}/assets/{relativePath...}`

Every request requires `Authorization: Bearer <scene-grant>`. The grant is not an InRealm session token. It must be sent only to this configured origin.

The origin verifies signature, issuer, audience, scope, expiry and signed world/package/version claims. It returns 403 when the URL path does not match the signed claims. It verifies the exact manifest digest before returning the manifest. Asset paths must be declared in that manifest; the origin verifies the asset digest before streaming bytes.

## Limits and behavior

- Manifest: 64 KiB.
- GLB: 512 MiB.
- Collision CSV: 4 MiB.
- Heightmap CSV: 16 MiB.
- Ingestion rejects packages with more than 256 filesystem entries or more than 16 path segments; total staged bytes are capped at the sum of the per-file maxima.
- All responses use `Cache-Control: private, no-store`. The origin computes and sets `Content-Length` from the opened regular file and rejects files whose size exceeds the manifest-type limit.
- Manifest and asset files are integrity-checked before any response body is written.
- Only the v1 manifest fields used by the Viewer package contract are accepted.
- No redirects, remote URL fetches, upload endpoint, arbitrary object key, query-token authentication, or CORS wildcard are implemented.

## Important limitations before production

1. This adapter is local filesystem only. A production S3/R2/CDN adapter still needs private bucket policy, server-generated object keys, immutable object versioning and equivalent per-object authorization.
2. A trusted local ingestion CLI is now available: `go run ./cmd/scene-ingest --source <package-dir> --root <storage-root> --world <world-uuid> --package <package-uuid> --version <version>`. It validates the exact v1 manifest, checks every declared asset digest and size, rejects symlinks and undeclared files, bounds filesystem entry count/path depth/total bytes, serializes publication with an exclusive per-version lock, then atomically stages an immutable version directory. It does not expose an upload endpoint and must only be run by a trusted operator against a trusted local source directory. The owner then publishes catalog metadata with the same `package_id` and returned `manifest_sha256`, omitting `manifest_url`.
3. The service currently uses filesystem symlink resolution and containment checks. Keep the storage root writable only by trusted processes to prevent concurrent filesystem mutation/TOCTOU attacks; a hardened platform-specific open-beneath implementation should replace this before multi-tenant hostile-host deployment.
4. TLS is expected at a trusted reverse proxy/load balancer; the Go listener itself is plain HTTP. Configure TLS, origin isolation, request rate limits, access logs with Authorization redaction, and network policy at deployment.
5. Grants live for up to five minutes. Entitlement revocation after issuance is not immediate.
6. The grant has a `jti`, but this v1 adapter does not persist a token revocation/consumption list. Short expiry is the current replay window.
7. No byte-range support is implemented. Viewer should use bounded full-object downloads and restart after interruption.
8. The adapter verifies SHA-256 integrity, not publisher identity or copyright/license ownership.
9. Only GET is exposed. HEAD, byte ranges, conditional requests and directory listings are intentionally unsupported; the Viewer must perform bounded full-object downloads and verify the digest before cache promotion.

## Trusted local package ingestion

Prepare a directory containing only `scene_manifest.json` and the assets declared by that manifest. The manifest and all declared assets must match the v1 schema and SHA-256 values. Generate a package UUID, then stage the bytes before publishing catalog metadata:

```sh
go run ./cmd/scene-ingest \
  --source ./prepared-forest-package \
  --root /srv/inrealm-scenes \
  --world <world-uuid> \
  --package <package-uuid> \
  --version 1.0.0
```

The command prints the exact manifest SHA-256. Only after successful staging, the authenticated world owner publishes the catalog record:

```http
POST /api/v1/worlds/<world-uuid>/scenes
Authorization: Bearer <inrealm-session>
Content-Type: application/json

{
  "package_id": "<same-package-uuid>",
  "scene_id": "forest",
  "version": "1.0.0",
  "name": "Forest",
  "manifest_sha256": "<digest-printed-by-scene-ingest>",
  "access_policy": "world_access"
}
```

The database migration allows an empty legacy `manifest_url` for these private-origin records. The catalog never exposes this field. The order matters: stage and verify bytes first; publish the catalog record only after staging succeeds. The local CLI is an operator tool, not a multi-tenant upload service.

## Local run

After generating a key pair with `go run ./cmd/scene-grant-keygen`, configure the private key only on InRealm and the matching public key on the origin:

```sh
INREALM_SCENE_STORAGE_ROOT=/srv/inrealm-scenes \
INREALM_SCENE_GRANT_PUBLIC_KEY='<base64-public-key>' \
INREALM_SCENE_ORIGIN_ADDR=127.0.0.1:8090 \
go run ./cmd/scene-origin
```

For production, build and deploy the origin as a separate process/container behind HTTPS and mount the package root read-only.

## Owner-authenticated quarantine upload intake (initial slice)

The InRealm API can optionally expose a separate upload-intake surface when
`INREALM_SCENE_QUARANTINE_ROOT` points to an existing real directory (not a symlink).
This directory must be separate from the scene-origin storage root and must not be
mounted by or readable from the `cmd/scene-origin` process. Only the InRealm API
process should write it; operators should restrict filesystem permissions and disk
capacity independently.

1. The authenticated world owner creates
   `POST /api/v1/worlds/{worldID}/scene-upload-sessions`.
2. The server creates an opaque UUID session. It accepts no caller-supplied path or
   filename, permits at most three active sessions per world, and expires sessions
   after one hour.
3. The owner sends one raw `application/octet-stream` body to
   `PUT /api/v1/scene-upload-sessions/{sessionID}/content`. The handler streams no
   more than 600 MiB to a temporary quarantine file, syncs it, creates the opaque
   `{sessionID}.bundle` object without overwriting an existing object, and records
   the byte count and SHA-256 in PostgreSQL.
4. Each session can accept only one upload. A failed/incomplete request resets the
   session for retry; expired or already-used sessions are rejected.

This is upload intake only. The bytes remain untrusted and quarantined: this slice
does not inspect archive contents, extract files, run malware scanning, create a
scene package, publish catalog metadata, or expose an upload-status/creator UI.
Do not promote these files into the origin storage root. The next stage must add an
isolated validation worker with archive traversal/bomb limits, strict manifest and
asset digest checks, malware/content scanning, cleanup of expired quarantine files,
and an explicit owner publish action. Configure request timeouts, rate limits and
disk quotas at the trusted ingress/proxy. Do not expose the quarantine directory
over HTTP.
