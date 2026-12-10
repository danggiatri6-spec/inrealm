-- Track the legacy Terrain version last mirrored into each default-layer chunk.
-- A layer-aware edit advances version without advancing this watermark. The legacy
-- bridge can then reject a stale overwrite instead of silently replacing newer data.
ALTER TABLE world_terrain_layer_chunks
    ADD COLUMN IF NOT EXISTS legacy_source_version BIGINT NOT NULL DEFAULT 0
    CHECK (legacy_source_version >= 0);

UPDATE world_terrain_layer_chunks lc
SET legacy_source_version = COALESCE((
    SELECT c.version
    FROM world_terrain_chunks c
    WHERE c.world_id = lc.world_id
      AND c.chunk_x = lc.chunk_x
      AND c.chunk_y = lc.chunk_y
), 0)
WHERE lc.layer_id = (
    SELECT l.id
    FROM world_terrain_layers l
    WHERE l.world_id = lc.world_id
    ORDER BY l.created_at, l.id
    LIMIT 1
);
