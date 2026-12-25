-- A Skybox is a registered SL-space volume that selects one published InRealm scene.
-- Coordinates are region-local metres; X/Y bounds are half-open to avoid edge ambiguity.
CREATE TABLE IF NOT EXISTS world_skybox_bindings (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    skybox_id UUID NOT NULL,
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    scene_package_id UUID NOT NULL,
    room_key TEXT NOT NULL CHECK (length(room_key) BETWEEN 1 AND 128),
    grid_id TEXT NOT NULL CHECK (grid_id ~ '^[a-z0-9][a-z0-9._-]{0,31}$'),
    region_id UUID NOT NULL,
    region_handle BIGINT NOT NULL CHECK (region_handle >= 0),
    min_x DOUBLE PRECISION NOT NULL,
    min_y DOUBLE PRECISION NOT NULL,
    min_z DOUBLE PRECISION NOT NULL,
    max_x DOUBLE PRECISION NOT NULL,
    max_y DOUBLE PRECISION NOT NULL,
    max_z DOUBLE PRECISION NOT NULL,
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT world_skybox_scene_package_fk
        FOREIGN KEY (scene_package_id, world_id)
        REFERENCES world_scene_packages(id, world_id) ON DELETE RESTRICT,
    CONSTRAINT world_skybox_xy_bounds_check CHECK (
        min_x >= 0 AND min_y >= 0 AND max_x <= 256 AND max_y <= 256
        AND min_x < max_x AND min_y < max_y
    ),
    CONSTRAINT world_skybox_z_bounds_check CHECK (min_z < max_z),
    CONSTRAINT world_skybox_grid_skybox_unique UNIQUE (grid_id, skybox_id)
);
CREATE INDEX IF NOT EXISTS world_skybox_resolve_idx
    ON world_skybox_bindings(grid_id, region_id, region_handle)
    WHERE active = TRUE;
CREATE INDEX IF NOT EXISTS world_skybox_world_idx
    ON world_skybox_bindings(world_id, active);
