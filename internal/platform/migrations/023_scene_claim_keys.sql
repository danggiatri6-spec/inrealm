-- One-time claim keys bridge a verified Scene purchase/order to a user-owned package entitlement.
-- Raw keys are returned only at issuance; only SHA-256 digests are persisted.
CREATE TABLE IF NOT EXISTS scene_claim_keys (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    scene_package_id UUID NOT NULL REFERENCES world_scene_packages(id) ON DELETE CASCADE,
    key_sha256 CHAR(64) NOT NULL UNIQUE CHECK (key_sha256 ~ '^[0-9a-f]{64}$'),
    source_reference TEXT NOT NULL UNIQUE CHECK (length(source_reference) BETWEEN 1 AND 200),
    issued_by UUID NOT NULL REFERENCES users(id),
    expires_at TIMESTAMPTZ,
    claimed_by UUID REFERENCES users(id),
    claimed_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((claimed_by IS NULL) = (claimed_at IS NULL)),
    CHECK (expires_at IS NULL OR expires_at > created_at)
);
CREATE INDEX IF NOT EXISTS scene_claim_keys_package_created_idx
    ON scene_claim_keys(world_id, scene_package_id, created_at DESC);
CREATE INDEX IF NOT EXISTS scene_claim_keys_unclaimed_idx
    ON scene_claim_keys(expires_at, created_at)
    WHERE claimed_at IS NULL AND revoked_at IS NULL;
COMMENT ON TABLE scene_claim_keys IS
    'One-time opaque claim credentials. Issuance must follow verified purchase/order fulfillment; raw keys are never stored.';
