# Scene Claim Keys & Customer Scene Library — v1

**Status:** Implemented backend slice. This is not a payment processor or public marketplace.

## Customer flow

1. A trusted commerce/order fulfillment component verifies that an order or promotion grants a specific published Scene Package.
2. That trusted component calls the internal `SQLStore.IssueSceneClaimKey` boundary with a unique order reference. It receives a one-time key exactly once.
3. The customer signs in to InRealm and submits the key to `POST /api/v1/scene-claims/redeem`.
4. The backend hashes the supplied key, locks the matching claim row, checks expiry/revocation/package publication/world lifecycle and active account status, then atomically creates a `purchase` Scene entitlement and marks the key claimed.
5. The customer lists claimed Scenes through `GET /api/v1/me/scenes`.

## Security

- Keys contain 256 bits of random entropy and use the `IRSC-` prefix.
- Only SHA-256 digests are persisted; the raw key is returned once at issuance and is never stored.
- Claim redemption is authenticated and the user ID always comes from the authenticated principal.
- A key is single-use. Concurrent claims serialize on the claim row; only one transaction can succeed.
- Expired, revoked, already claimed, unpublished or inactive-world keys fail closed.
- There is no public key-issuance endpoint. Client-submitted payment status is never trusted.
- A purchase entitlement is distinct from deployment authorization, Skybox binding and recurring hosting subscription.

## API

### Redeem a Scene

`POST /api/v1/scene-claims/redeem`

Request:

```json
{ "key": "IRSC-..." }
```

Returns `201` and the claimed Scene metadata. Invalid key format returns `400`; unavailable/used key returns `409`.

### My Scenes

`GET /api/v1/me/scenes`

Returns the authenticated user's active, non-revoked purchase entitlements with immutable package IDs and versions. This is the starting point for the customer management page.

## Explicitly not implemented

- Marketplace listings, checkout, payment provider and refunds.
- External verified order webhook and automatic key issuance.
- Scene deployment creation and SL Sim/position binding from the customer page.
- Monthly hosting subscription and invoice collection.
- InRealm Prim metering and price bands.

A claimed Scene license does not mean its deployment is free. Hosting and runtime capacity are billed separately under a future subscription contract.
