-- SL-style land parcel allocation for native InRealm worlds.
-- A region is 256m x 256m and consists of 64 x 64 land units (4m x 4m).
-- Parcel allocation is independent of terrain chunk layout/elevation.

CREATE TABLE IF NOT EXISTS world_land_regions (
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    region_x INTEGER NOT NULL,
    region_y INTEGER NOT NULL,
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    land_impact_capacity BIGINT NOT NULL DEFAULT 22500 CHECK (land_impact_capacity > 0),
    object_bonus NUMERIC(4,3) NOT NULL DEFAULT 1.000 CHECK (object_bonus >= 1.000 AND object_bonus <= 10.000),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (world_id, region_x, region_y)
);

CREATE TABLE IF NOT EXISTS world_land_parcels (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    world_id UUID NOT NULL,
    region_x INTEGER NOT NULL,
    region_y INTEGER NOT NULL,
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    description TEXT NOT NULL DEFAULT '' CHECK (length(description) <= 512),
    owner_user_id UUID REFERENCES users(id) ON DELETE RESTRICT,
    owner_group_id UUID,
    is_public BOOLEAN NOT NULL DEFAULT TRUE,
    allow_build BOOLEAN NOT NULL DEFAULT TRUE,
    allow_object_entry BOOLEAN NOT NULL DEFAULT TRUE,
    allow_scripts BOOLEAN NOT NULL DEFAULT TRUE,
    allow_terraform BOOLEAN NOT NULL DEFAULT FALSE,
    allow_fly BOOLEAN NOT NULL DEFAULT TRUE,
    allow_damage BOOLEAN NOT NULL DEFAULT FALSE,
    restrict_push BOOLEAN NOT NULL DEFAULT FALSE,
    -- Cached usage for this parcel; transactionally reconciled against linkset records.
    used_land_impact BIGINT NOT NULL DEFAULT 0 CHECK (used_land_impact >= 0),
    for_sale BOOLEAN NOT NULL DEFAULT FALSE,
    sale_price BIGINT NOT NULL DEFAULT 0 CHECK (sale_price >= 0),
    landing_cell_x SMALLINT,
    landing_cell_y SMALLINT,
    landing_yaw DOUBLE PRECISION NOT NULL DEFAULT 0,
    archived_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT world_land_parcels_region_fk
        FOREIGN KEY (world_id, region_x, region_y)
        REFERENCES world_land_regions(world_id, region_x, region_y) ON DELETE CASCADE,
    CONSTRAINT world_land_parcels_owner_check
        CHECK ((owner_user_id IS NOT NULL)::int + (owner_group_id IS NOT NULL)::int = 1),
    CONSTRAINT world_land_parcels_landing_x_check
        CHECK (landing_cell_x IS NULL OR landing_cell_x BETWEEN 0 AND 63),
    CONSTRAINT world_land_parcels_landing_y_check
        CHECK (landing_cell_y IS NULL OR landing_cell_y BETWEEN 0 AND 63),
    CONSTRAINT world_land_parcels_landing_pair_check
        CHECK ((landing_cell_x IS NULL) = (landing_cell_y IS NULL)),
    CONSTRAINT world_land_parcels_landing_yaw_check
        CHECK (landing_yaw >= -6.283185307179586 AND landing_yaw <= 6.283185307179586),
    UNIQUE (id, world_id, region_x, region_y)
);

CREATE TABLE IF NOT EXISTS world_land_cells (
    world_id UUID NOT NULL,
    region_x INTEGER NOT NULL,
    region_y INTEGER NOT NULL,
    cell_x SMALLINT NOT NULL CHECK (cell_x BETWEEN 0 AND 63),
    cell_y SMALLINT NOT NULL CHECK (cell_y BETWEEN 0 AND 63),
    parcel_id UUID NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (world_id, region_x, region_y, cell_x, cell_y),
    CONSTRAINT world_land_cells_region_fk
        FOREIGN KEY (world_id, region_x, region_y)
        REFERENCES world_land_regions(world_id, region_x, region_y) ON DELETE CASCADE,
    CONSTRAINT world_land_cells_parcel_fk
        FOREIGN KEY (parcel_id, world_id, region_x, region_y)
        REFERENCES world_land_parcels(id, world_id, region_x, region_y) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS world_land_parcels_owner_idx
    ON world_land_parcels(world_id, owner_user_id) WHERE archived_at IS NULL;
CREATE INDEX IF NOT EXISTS world_land_parcels_group_idx
    ON world_land_parcels(world_id, owner_group_id) WHERE archived_at IS NULL;
CREATE INDEX IF NOT EXISTS world_land_cells_parcel_idx
    ON world_land_cells(parcel_id);
