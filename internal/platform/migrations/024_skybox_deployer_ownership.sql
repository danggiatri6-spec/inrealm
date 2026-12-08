-- Track who deployed a purchased Scene into an SL Skybox.
-- Existing registrations are attributed to the owning world because older records
-- were only creatable by the world owner/admin.
ALTER TABLE world_skybox_bindings
    ADD COLUMN IF NOT EXISTS created_by_user_id UUID REFERENCES users(id) ON DELETE RESTRICT;

UPDATE world_skybox_bindings b
SET created_by_user_id = w.owner_user_id
FROM worlds w
WHERE b.world_id = w.id AND b.created_by_user_id IS NULL;

ALTER TABLE world_skybox_bindings
    ALTER COLUMN created_by_user_id SET NOT NULL;

CREATE INDEX IF NOT EXISTS world_skybox_created_by_idx
    ON world_skybox_bindings(created_by_user_id, created_at DESC);
