-- Creator assets are owner-scoped immutable binaries, distinct from package uploads.
-- A source revision pins exact asset versions so later uploads cannot change old saves.

ALTER TABLE creator_scene_projects
    ADD CONSTRAINT creator_scene_projects_id_owner_unique UNIQUE (id, owner_user_id);

CREATE TABLE creator_assets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    display_name TEXT NOT NULL CHECK (length(display_name) BETWEEN 1 AND 160),
    asset_kind TEXT NOT NULL CHECK (asset_kind IN (
        'model', 'texture', 'material', 'audio', 'animation', 'script', 'other'
    )),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    archived_at TIMESTAMPTZ,
    UNIQUE (id, owner_user_id)
);

CREATE INDEX creator_assets_owner_updated_idx
    ON creator_assets(owner_user_id, updated_at DESC)
    WHERE archived_at IS NULL;

-- A version row is created only after quarantine inspection and digest verification.
-- The storage key is an opaque server-generated key, never a client filesystem path.
CREATE TABLE creator_asset_versions (
    asset_id UUID NOT NULL,
    owner_user_id UUID NOT NULL,
    version BIGINT NOT NULL CHECK (version > 0),
    media_type TEXT NOT NULL CHECK (length(media_type) BETWEEN 1 AND 127),
    content_sha256 CHAR(64) NOT NULL CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
    byte_size BIGINT NOT NULL CHECK (byte_size > 0),
    storage_key TEXT NOT NULL UNIQUE CHECK (length(storage_key) BETWEEN 1 AND 512),
    created_by UUID NOT NULL REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (asset_id, version),
    UNIQUE (asset_id, version, owner_user_id),
    FOREIGN KEY (asset_id, owner_user_id)
        REFERENCES creator_assets(id, owner_user_id) ON DELETE RESTRICT
);

-- Source revisions reference exact immutable versions, not "latest" asset aliases.
CREATE TABLE creator_scene_revision_assets (
    project_id UUID NOT NULL,
    owner_user_id UUID NOT NULL,
    revision BIGINT NOT NULL,
    asset_id UUID NOT NULL,
    asset_version BIGINT NOT NULL,
    logical_path TEXT NOT NULL CHECK (
        length(logical_path) BETWEEN 1 AND 512
        AND position(chr(92) IN logical_path) = 0
        AND logical_path !~ '(^/|(^|/)\\.\\.?(/|$))'
    ),
    asset_role TEXT NOT NULL DEFAULT 'resource' CHECK (
        asset_role IN ('scene_model', 'texture', 'material', 'audio', 'animation', 'script', 'resource')
    ),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, revision, logical_path),
    FOREIGN KEY (project_id, owner_user_id)
        REFERENCES creator_scene_projects(id, owner_user_id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, revision)
        REFERENCES creator_scene_project_revisions(project_id, revision) ON DELETE CASCADE,
    FOREIGN KEY (asset_id, asset_version, owner_user_id)
        REFERENCES creator_asset_versions(asset_id, version, owner_user_id) ON DELETE RESTRICT
);

CREATE INDEX creator_scene_revision_assets_asset_idx
    ON creator_scene_revision_assets(asset_id, asset_version);

COMMENT ON TABLE creator_assets IS
    'Owner-scoped Creator asset identities. Binary content is represented by immutable versions.';
COMMENT ON TABLE creator_asset_versions IS
    'Append-only verified binary versions. New content always creates a new version row and storage key.';
COMMENT ON TABLE creator_scene_revision_assets IS
    'Exact owner-matched asset version pins for immutable Creator source revisions.';

-- Published binary version identity and storage location can never be rewritten.
CREATE OR REPLACE FUNCTION reject_creator_asset_version_mutation()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'creator asset versions are immutable; create a new version';
END;
$$;

CREATE TRIGGER creator_asset_versions_immutable
    BEFORE UPDATE OR DELETE ON creator_asset_versions
    FOR EACH ROW EXECUTE FUNCTION reject_creator_asset_version_mutation();
