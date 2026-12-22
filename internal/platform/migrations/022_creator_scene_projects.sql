-- Editable Creator source projects are separate from immutable published Scene Packages.
-- Save As creates a new project/revision while reusing immutable asset references in the document.
CREATE TABLE IF NOT EXISTS creator_scene_projects (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    description TEXT NOT NULL DEFAULT '' CHECK (length(description) <= 1000),
    current_revision BIGINT NOT NULL DEFAULT 1 CHECK (current_revision > 0),
    source_project_id UUID REFERENCES creator_scene_projects(id) ON DELETE RESTRICT,
    source_revision BIGINT,
    status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'archived')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT creator_scene_source_lineage_check CHECK (
        (source_project_id IS NULL AND source_revision IS NULL) OR
        (source_project_id IS NOT NULL AND source_revision > 0)
    )
);

CREATE INDEX IF NOT EXISTS creator_scene_projects_owner_updated_idx
    ON creator_scene_projects(owner_user_id, updated_at DESC)
    WHERE status = 'draft';

CREATE TABLE IF NOT EXISTS creator_scene_project_revisions (
    project_id UUID NOT NULL REFERENCES creator_scene_projects(id) ON DELETE CASCADE,
    revision BIGINT NOT NULL CHECK (revision > 0),
    schema_version TEXT NOT NULL CHECK (length(schema_version) BETWEEN 1 AND 32),
    document JSONB NOT NULL CHECK (
        jsonb_typeof(document) = 'object'
        AND jsonb_typeof(document->'schema_version') = 'string'
        AND document->>'schema_version' = schema_version
        AND octet_length(document::text) <= 1048576
    ),
    created_by UUID NOT NULL REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, revision)
);

COMMENT ON TABLE creator_scene_projects IS
    'Editable Creator source projects; distinct from immutable runtime Scene Packages.';
COMMENT ON TABLE creator_scene_project_revisions IS
    'Immutable, versioned source snapshots. Save As copies a selected snapshot into a new project.';
