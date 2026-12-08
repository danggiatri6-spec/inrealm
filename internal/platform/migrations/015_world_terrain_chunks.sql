-- Versioned InRealm terrain chunks. Terrain is the source of truth for
-- land, seabed and underground elevation; water depth is always derived.
CREATE TABLE IF NOT EXISTS world_terrain_chunks (
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    chunk_x INTEGER NOT NULL,
    chunk_y INTEGER NOT NULL,
    samples_per_side SMALLINT NOT NULL
        CHECK (samples_per_side BETWEEN 2 AND 129),
    chunk_world_size DOUBLE PRECISION NOT NULL
        CHECK (chunk_world_size > 0 AND chunk_world_size < 1000000),
    sample_spacing DOUBLE PRECISION NOT NULL
        CHECK (sample_spacing > 0 AND sample_spacing < 1000000),
    elevations JSONB NOT NULL
        CHECK (
            jsonb_typeof(elevations) = 'array'
            AND jsonb_array_length(elevations) = samples_per_side * samples_per_side
        ),
    version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
    updated_by UUID NOT NULL REFERENCES users(id),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (world_id, chunk_x, chunk_y),
    CHECK (
        abs(sample_spacing * (samples_per_side - 1) - chunk_world_size) <= GREATEST(0.0001, chunk_world_size * 0.000001)
    )
);

CREATE INDEX IF NOT EXISTS world_terrain_chunks_updated_at_idx
    ON world_terrain_chunks(world_id, updated_at);
