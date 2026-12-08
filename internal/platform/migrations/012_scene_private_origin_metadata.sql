-- Allow catalog records whose bytes are served from the configured private scene origin.
-- The legacy manifest_url remains available for old records, but new private-origin
-- packages intentionally store an empty string and are addressed by signed package claims.
ALTER TABLE world_scene_packages
    DROP CONSTRAINT IF EXISTS world_scene_packages_manifest_url_check;

ALTER TABLE world_scene_packages
    ADD CONSTRAINT world_scene_packages_manifest_url_check
    CHECK (manifest_url = '' OR manifest_url LIKE 'https://%');
