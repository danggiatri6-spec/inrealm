-- Scene package catalog metadata. Binary assets remain in an external HTTPS object store/CDN.
CREATE TABLE IF NOT EXISTS world_scene_packages (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    scene_id TEXT NOT NULL CHECK (scene_id ~ '^[a-z0-9][a-z0-9_-]{0,95}$'),
    version TEXT NOT NULL CHECK (length(version) BETWEEN 1 AND 64),
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    description TEXT NOT NULL DEFAULT '' CHECK (length(description) <= 1000),
    manifest_url TEXT NOT NULL CHECK (manifest_url LIKE 'https://%'),
    manifest_sha256 TEXT NOT NULL CHECK (manifest_sha256 ~ '^[0-9a-f]{64}$'),
    status TEXT NOT NULL DEFAULT 'published' CHECK (status IN ('published', 'disabled')),
    published_by UUID NOT NULL REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (world_id, scene_id, version)
);
CREATE INDEX IF NOT EXISTS world_scene_packages_catalog_idx
    ON world_scene_packages(world_id, status, name);
