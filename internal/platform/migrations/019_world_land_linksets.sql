-- Authoritative world object/linkset ledger for SL-compatible Land Impact.
-- Depends on 016_world_land_parcels.sql. Runtime mutations must update this table,
-- parcel usage counters and world events in one transaction.

CREATE TABLE IF NOT EXISTS world_land_linksets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    world_id UUID NOT NULL,
    region_x INTEGER NOT NULL,
    region_y INTEGER NOT NULL,
    parcel_id UUID NOT NULL,
    owner_user_id UUID REFERENCES users(id) ON DELETE RESTRICT,
    owner_group_id UUID,
    prim_count INTEGER NOT NULL CHECK (prim_count > 0),
    is_mesh BOOLEAN NOT NULL DEFAULT FALSE,
    physics_shape TEXT NOT NULL DEFAULT 'prim'
        CHECK (physics_shape IN ('prim', 'convex_hull', 'none')),
    root_physics_shape TEXT NOT NULL DEFAULT 'prim'
        CHECK (root_physics_shape IN ('prim', 'convex_hull')),
    uses_normal_or_specular_map BOOLEAN NOT NULL DEFAULT FALSE,
    land_impact_profile TEXT NOT NULL DEFAULT 'second-life',
    land_impact_profile_version TEXT NOT NULL DEFAULT 'sl-li-2024-04',
    land_impact_known BOOLEAN NOT NULL DEFAULT FALSE,
    land_impact BIGINT CHECK (land_impact IS NULL OR land_impact > 0),
    download_weight DOUBLE PRECISION,
    physics_weight DOUBLE PRECISION,
    server_weight DOUBLE PRECISION,
    weight_source TEXT,
    weight_input_digest TEXT,
    object_payload JSONB NOT NULL DEFAULT '{}'::jsonb
        CHECK (jsonb_typeof(object_payload) = 'object'),
    transform JSONB NOT NULL DEFAULT '{}'::jsonb
        CHECK (jsonb_typeof(transform) = 'object'),
    state TEXT NOT NULL DEFAULT 'active'
        CHECK (state IN ('active', 'returned', 'deleted')),
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ,
    CONSTRAINT world_land_linksets_owner_check
        CHECK ((owner_user_id IS NOT NULL)::int + (owner_group_id IS NOT NULL)::int = 1),
    CONSTRAINT world_land_linksets_weights_check
        CHECK (
            (download_weight IS NULL OR (download_weight >= 0 AND download_weight < 'Infinity'::float8)) AND
            (physics_weight IS NULL OR (physics_weight >= 0 AND physics_weight < 'Infinity'::float8)) AND
            (server_weight IS NULL OR (server_weight >= 0 AND server_weight < 'Infinity'::float8))
        ),
    CONSTRAINT world_land_linksets_known_check
        CHECK (
            (land_impact_known = FALSE AND land_impact IS NULL) OR
            (land_impact_known = TRUE AND land_impact IS NOT NULL)
        ),
    CONSTRAINT world_land_linksets_modern_provenance_check
        CHECK (
            land_impact_known = FALSE OR
            (is_mesh = FALSE AND physics_shape = 'prim' AND root_physics_shape = 'prim'
                AND uses_normal_or_specular_map = FALSE) OR
            (download_weight IS NOT NULL AND physics_weight IS NOT NULL
                AND server_weight IS NOT NULL AND length(COALESCE(weight_source, '')) > 0
                AND length(COALESCE(weight_input_digest, '')) = 64)
        ),
    CONSTRAINT world_land_linksets_parcel_fk
        FOREIGN KEY (parcel_id, world_id, region_x, region_y)
        REFERENCES world_land_parcels(id, world_id, region_x, region_y)
        ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS world_land_linksets_parcel_active_idx
    ON world_land_linksets(parcel_id, id)
    WHERE state = 'active' AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS world_land_linksets_owner_region_active_idx
    ON world_land_linksets(world_id, region_x, region_y, owner_user_id)
    WHERE state = 'active' AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS world_land_linksets_group_region_active_idx
    ON world_land_linksets(world_id, region_x, region_y, owner_group_id)
    WHERE state = 'active' AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS world_land_linksets_world_region_active_idx
    ON world_land_linksets(world_id, region_x, region_y)
    WHERE state = 'active' AND deleted_at IS NULL;
