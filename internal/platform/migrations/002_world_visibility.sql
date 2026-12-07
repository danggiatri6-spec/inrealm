-- Separate the product space type from visitor visibility.
-- "public" is an access policy, not a kind of world. Existing rows using the
-- old overloaded value are preserved as Resident worlds with public visibility.

ALTER TABLE worlds
    ADD COLUMN IF NOT EXISTS visibility TEXT NOT NULL DEFAULT 'private';

UPDATE worlds
SET world_type = 'resident', visibility = 'public'
WHERE world_type = 'public';

ALTER TABLE worlds
    DROP CONSTRAINT IF EXISTS worlds_world_type_check;

ALTER TABLE worlds
    ADD CONSTRAINT worlds_world_type_check
    CHECK (world_type IN ('resident', 'commercial'));

ALTER TABLE worlds
    ADD CONSTRAINT worlds_visibility_check
    CHECK (visibility IN ('private', 'public', 'invite_only'));

CREATE INDEX IF NOT EXISTS worlds_visibility_state_idx
    ON worlds(visibility, lifecycle_state);
