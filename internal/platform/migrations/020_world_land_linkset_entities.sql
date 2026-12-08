-- Bind the authoritative land-impact linkset ledger to the runtime entity
-- visible to the Viewer. One active linkset owns at most one runtime entity.
ALTER TABLE world_land_linksets
    ADD COLUMN IF NOT EXISTS entity_id UUID;

ALTER TABLE world_land_linksets
    ADD CONSTRAINT world_land_linksets_entity_fk
    FOREIGN KEY (entity_id) REFERENCES world_entities(id) ON DELETE RESTRICT;

CREATE UNIQUE INDEX IF NOT EXISTS world_land_linksets_entity_active_unique_idx
    ON world_land_linksets(entity_id)
    WHERE entity_id IS NOT NULL AND state='active' AND deleted_at IS NULL;
