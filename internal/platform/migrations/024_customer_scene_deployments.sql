-- Customer-owned deployments reference an immutable creator package without
-- changing the package's source World. Runtime tenancy belongs to the buyer's
-- target World; source content and license remain attached to the publisher.
CREATE TABLE IF NOT EXISTS scene_deployments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    target_world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    source_world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE RESTRICT,
    source_package_id UUID NOT NULL,
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    skybox_id UUID NOT NULL,
    room_key TEXT NOT NULL CHECK (length(room_key) BETWEEN 1 AND 64),
    grid_id TEXT NOT NULL CHECK (grid_id ~ '^[a-z0-9][a-z0-9._-]{0,31}$'),
    region_id UUID NOT NULL,
    region_handle BIGINT NOT NULL CHECK (region_handle >= 0),
    min_x DOUBLE PRECISION NOT NULL,
    min_y DOUBLE PRECISION NOT NULL,
    min_z DOUBLE PRECISION NOT NULL,
    max_x DOUBLE PRECISION NOT NULL,
    max_y DOUBLE PRECISION NOT NULL,
    max_z DOUBLE PRECISION NOT NULL,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended')),
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT scene_deployment_source_package_fk
        FOREIGN KEY (source_package_id, source_world_id)
        REFERENCES world_scene_packages(id, world_id) ON DELETE RESTRICT,
    CONSTRAINT scene_deployment_xy_bounds_check CHECK (
        min_x >= 0 AND min_y >= 0 AND max_x <= 256 AND max_y <= 256
        AND min_x < max_x AND min_y < max_y
    ),
    CONSTRAINT scene_deployment_z_bounds_check CHECK (min_z < max_z),
    CONSTRAINT scene_deployment_grid_skybox_unique UNIQUE (grid_id, skybox_id),
    CONSTRAINT scene_deployment_target_room_unique UNIQUE (target_world_id, room_key)
);
CREATE INDEX IF NOT EXISTS scene_deployments_owner_idx
    ON scene_deployments(owner_user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS scene_deployments_resolve_idx
    ON scene_deployments(grid_id, region_id, region_handle)
    WHERE status = 'active';
CREATE INDEX IF NOT EXISTS scene_deployments_target_world_idx
    ON scene_deployments(target_world_id, status);
