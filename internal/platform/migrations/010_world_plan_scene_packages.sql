-- Server-controlled mapping from a world subscription plan to the scene packages it unlocks.
CREATE TABLE IF NOT EXISTS world_plan_scene_packages (
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    plan_code TEXT NOT NULL CHECK (plan_code ~ '^[a-z0-9][a-z0-9_-]{0,63}$'),
    scene_package_id UUID NOT NULL REFERENCES world_scene_packages(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (world_id, plan_code, scene_package_id)
);
CREATE INDEX IF NOT EXISTS world_plan_scene_packages_package_idx
    ON world_plan_scene_packages(scene_package_id);

-- A package may only be unlocked by a plan in the same world. The composite
-- relationship is enforced by the write path because package IDs are globally unique.
