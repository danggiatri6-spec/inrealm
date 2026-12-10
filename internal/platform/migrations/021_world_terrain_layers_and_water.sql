-- InRealm multi-layer terrain and per-layer water foundation.
-- Existing world_terrain_chunks remains the legacy/default-layer compatibility API.
-- New layer-aware writes use world_terrain_layer_chunks and are versioned independently.

CREATE TABLE IF NOT EXISTS world_terrain_layers (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    name TEXT NOT NULL DEFAULT 'Ground',
    reference_elevation_m DOUBLE PRECISION NOT NULL DEFAULT 0
        CHECK (reference_elevation_m > '-Infinity'::float8 AND reference_elevation_m < 'Infinity'::float8),
    min_height_offset_m DOUBLE PRECISION NOT NULL DEFAULT -100000
        CHECK (min_height_offset_m > '-Infinity'::float8 AND min_height_offset_m < 'Infinity'::float8),
    max_height_offset_m DOUBLE PRECISION NOT NULL DEFAULT 100000
        CHECK (max_height_offset_m > '-Infinity'::float8 AND max_height_offset_m < 'Infinity'::float8),
    version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT world_terrain_layers_height_range_check
        CHECK (min_height_offset_m < max_height_offset_m),
    CONSTRAINT world_terrain_layers_world_id_id_unique UNIQUE (world_id, id)
);

CREATE INDEX IF NOT EXISTS world_terrain_layers_world_id_idx
    ON world_terrain_layers(world_id, created_at, id);

-- Existing worlds receive one default layer. A trigger ensures newly created worlds
-- also have a layer without requiring a breaking change to world creation APIs.
INSERT INTO world_terrain_layers (world_id, name)
SELECT w.id, 'Ground'
FROM worlds w
WHERE NOT EXISTS (
    SELECT 1 FROM world_terrain_layers l WHERE l.world_id = w.id
);

CREATE OR REPLACE FUNCTION create_default_world_terrain_layer()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO world_terrain_layers (world_id, name)
    VALUES (NEW.id, 'Ground')
    ON CONFLICT DO NOTHING;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS worlds_create_default_terrain_layer ON worlds;
CREATE TRIGGER worlds_create_default_terrain_layer
AFTER INSERT ON worlds
FOR EACH ROW EXECUTE FUNCTION create_default_world_terrain_layer();

CREATE TABLE IF NOT EXISTS world_terrain_layer_chunks (
    world_id UUID NOT NULL,
    layer_id UUID NOT NULL,
    chunk_x INTEGER NOT NULL,
    chunk_y INTEGER NOT NULL,
    samples_per_side SMALLINT NOT NULL
        CHECK (samples_per_side BETWEEN 2 AND 129),
    chunk_world_size DOUBLE PRECISION NOT NULL
        CHECK (chunk_world_size > 0 AND chunk_world_size < 1000000),
    sample_spacing DOUBLE PRECISION NOT NULL
        CHECK (sample_spacing > 0 AND sample_spacing < 1000000),
    height_offsets JSONB NOT NULL
        CHECK (
            jsonb_typeof(height_offsets) = 'array'
            AND jsonb_array_length(height_offsets) = samples_per_side * samples_per_side
        ),
    version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
    updated_by UUID NOT NULL REFERENCES users(id),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (world_id, layer_id, chunk_x, chunk_y),
    FOREIGN KEY (world_id, layer_id)
        REFERENCES world_terrain_layers(world_id, id) ON DELETE CASCADE,
    CHECK (
        abs(sample_spacing * (samples_per_side - 1) - chunk_world_size)
        <= GREATEST(0.0001, chunk_world_size * 0.000001)
    )
);

CREATE INDEX IF NOT EXISTS world_terrain_layer_chunks_updated_at_idx
    ON world_terrain_layer_chunks(world_id, layer_id, updated_at);

-- Backfill existing single-layer terrain into each world's default layer.
-- Default layers use reference elevation 0 m, so legacy elevations remain valid offsets.
INSERT INTO world_terrain_layer_chunks (
    world_id, layer_id, chunk_x, chunk_y, samples_per_side,
    chunk_world_size, sample_spacing, height_offsets, version, updated_by, updated_at
)
SELECT c.world_id, l.id, c.chunk_x, c.chunk_y, c.samples_per_side,
       c.chunk_world_size, c.sample_spacing, c.elevations, c.version, c.updated_by, c.updated_at
FROM world_terrain_chunks c
JOIN LATERAL (
    SELECT id FROM world_terrain_layers
    WHERE world_id = c.world_id
    ORDER BY created_at, id
    LIMIT 1
) l ON TRUE
ON CONFLICT (world_id, layer_id, chunk_x, chunk_y) DO NOTHING;

CREATE TABLE IF NOT EXISTS world_terrain_layer_water (
    world_id UUID NOT NULL,
    layer_id UUID NOT NULL,
    surface_elevation_m DOUBLE PRECISION NOT NULL
        CHECK (surface_elevation_m > '-Infinity'::float8 AND surface_elevation_m < 'Infinity'::float8),
    water_config_version BIGINT NOT NULL DEFAULT 1 CHECK (water_config_version > 0),
    updated_by UUID NOT NULL REFERENCES users(id),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (world_id, layer_id),
    FOREIGN KEY (world_id, layer_id)
        REFERENCES world_terrain_layers(world_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS world_water_bodies (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    world_id UUID NOT NULL,
    layer_id UUID NOT NULL,
    water_type TEXT NOT NULL CHECK (water_type IN ('river', 'lake', 'ocean')),
    name TEXT NOT NULL DEFAULT '',
    -- Geometry is stored as validated GeoJSON-like coordinates in Scene-local XY space.
    -- Topology is validated by the API/domain layer; PostGIS is not required.
    geometry JSONB NOT NULL CHECK (jsonb_typeof(geometry) = 'object'),
    version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
    updated_by UUID NOT NULL REFERENCES users(id),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (world_id, layer_id)
        REFERENCES world_terrain_layers(world_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS world_water_bodies_layer_idx
    ON world_water_bodies(world_id, layer_id, water_type);
