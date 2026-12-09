-- Parcel identity binding for presentation-only SL panorama environments.
-- Existing 3D Skybox volume bindings remain unchanged and backward compatible.
CREATE TABLE IF NOT EXISTS world_parcel_panorama_bindings (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    scene_package_id UUID NOT NULL,
    room_key TEXT NOT NULL CHECK (length(room_key) BETWEEN 1 AND 128),
    grid_id TEXT NOT NULL CHECK (grid_id ~ '^[a-z0-9][a-z0-9._-]{0,31}$'),
    region_id UUID NOT NULL,
    region_handle BIGINT NOT NULL CHECK (region_handle >= 0),
    parcel_id UUID NOT NULL,
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT world_parcel_panorama_scene_package_fk
        FOREIGN KEY (scene_package_id, world_id)
        REFERENCES world_scene_packages(id, world_id) ON DELETE RESTRICT,
    CONSTRAINT world_parcel_panorama_identity_unique
        UNIQUE (grid_id, region_id, region_handle, parcel_id)
);
CREATE INDEX IF NOT EXISTS world_parcel_panorama_world_idx
    ON world_parcel_panorama_bindings(world_id, active);
