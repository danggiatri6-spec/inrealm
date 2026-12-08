-- Persist grant identifiers so private delivery origins can enforce immediate revocation.
-- Only opaque token IDs and authorization scope are stored; bearer tokens are never persisted.
CREATE TABLE IF NOT EXISTS scene_download_grants (
    token_id TEXT PRIMARY KEY CHECK (length(token_id) BETWEEN 16 AND 128),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    scene_package_id UUID NOT NULL REFERENCES world_scene_packages(id) ON DELETE CASCADE,
    issued_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    CHECK (expires_at > issued_at)
);

CREATE INDEX IF NOT EXISTS scene_download_grants_active_scope_idx
    ON scene_download_grants(user_id, world_id, scene_package_id, expires_at)
    WHERE revoked_at IS NULL;
CREATE INDEX IF NOT EXISTS scene_download_grants_expiry_idx
    ON scene_download_grants(expires_at);
