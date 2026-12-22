-- Runtime tenancy is the customer Target World; immutable scene content remains in the creator Source World.
-- Keep the binding explicit so a deployment cannot substitute another package or target world.
ALTER TABLE scene_deployments
    ADD CONSTRAINT scene_deployments_id_package_target_unique
    UNIQUE (id, source_package_id, target_world_id);

ALTER TABLE world_instances
    DROP CONSTRAINT world_instances_scene_world_fk;

ALTER TABLE world_instances
    ADD CONSTRAINT world_instances_scene_package_fk
        FOREIGN KEY (scene_package_id)
        REFERENCES world_scene_packages(id) ON DELETE RESTRICT,
    ADD COLUMN deployment_id UUID,
    ADD CONSTRAINT world_instances_deployment_scope_fk
        FOREIGN KEY (deployment_id, scene_package_id, world_id)
        REFERENCES scene_deployments(id, source_package_id, target_world_id)
        ON DELETE CASCADE;

CREATE INDEX IF NOT EXISTS world_instances_deployment_idx
    ON world_instances(deployment_id)
    WHERE deployment_id IS NOT NULL;

ALTER TABLE scene_download_grants
    ADD COLUMN deployment_id UUID REFERENCES scene_deployments(id) ON DELETE CASCADE,
    ADD COLUMN target_world_id UUID REFERENCES worlds(id) ON DELETE CASCADE;

ALTER TABLE scene_download_grants
    ADD CONSTRAINT scene_download_grants_deployment_scope_check
    CHECK (
        (deployment_id IS NULL AND target_world_id IS NULL)
        OR (deployment_id IS NOT NULL AND target_world_id IS NOT NULL)
    );

CREATE INDEX IF NOT EXISTS scene_download_grants_deployment_idx
    ON scene_download_grants(deployment_id, target_world_id, expires_at)
    WHERE deployment_id IS NOT NULL AND revoked_at IS NULL;
