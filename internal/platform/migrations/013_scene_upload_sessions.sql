-- Owner-scoped scene upload intake. Quarantine files are not served by scene-origin.
CREATE TABLE IF NOT EXISTS world_scene_upload_sessions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    status TEXT NOT NULL DEFAULT 'created'
        CHECK (status IN ('created', 'uploading', 'uploaded', 'validating', 'ready', 'failed', 'published', 'expired', 'cancelled')),
    max_bytes BIGINT NOT NULL CHECK (max_bytes > 0 AND max_bytes <= 629145600),
    content_bytes BIGINT CHECK (content_bytes IS NULL OR (content_bytes > 0 AND content_bytes <= max_bytes)),
    content_sha256 TEXT CHECK (content_sha256 IS NULL OR content_sha256 ~ '^[0-9a-f]{64}$'),
    expires_at TIMESTAMPTZ NOT NULL,
    uploaded_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (
        (status IN ('created', 'uploading') AND content_bytes IS NULL AND content_sha256 IS NULL AND uploaded_at IS NULL)
        OR
        (status NOT IN ('created', 'uploading') AND (content_bytes IS NULL OR content_sha256 IS NOT NULL))
    )
);

CREATE INDEX IF NOT EXISTS world_scene_upload_sessions_active_world_idx
    ON world_scene_upload_sessions(world_id, expires_at)
    WHERE status IN ('created', 'uploading');

CREATE INDEX IF NOT EXISTS world_scene_upload_sessions_owner_idx
    ON world_scene_upload_sessions(owner_user_id, created_at DESC);
