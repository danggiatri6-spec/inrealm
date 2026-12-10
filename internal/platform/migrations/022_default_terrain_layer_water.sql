-- Ensure every terrain layer has an independent water surface configuration.
-- The default surface is world elevation 0 m; layers remain independently editable.

INSERT INTO world_terrain_layer_water (
    world_id, layer_id, surface_elevation_m, water_config_version, updated_by
)
SELECT l.world_id, l.id, 0, 1, w.owner_user_id
FROM world_terrain_layers l
JOIN worlds w ON w.id = l.world_id
ON CONFLICT (world_id, layer_id) DO NOTHING;

CREATE OR REPLACE FUNCTION create_default_terrain_layer_water()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    owner_id UUID;
BEGIN
    SELECT owner_user_id INTO owner_id FROM worlds WHERE id = NEW.world_id;
    IF owner_id IS NULL THEN
        RAISE EXCEPTION 'world % has no owner for default water configuration', NEW.world_id;
    END IF;
    INSERT INTO world_terrain_layer_water (
        world_id, layer_id, surface_elevation_m, water_config_version, updated_by
    ) VALUES (NEW.world_id, NEW.id, 0, 1, owner_id)
    ON CONFLICT (world_id, layer_id) DO NOTHING;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS terrain_layers_create_default_water ON world_terrain_layers;
CREATE TRIGGER terrain_layers_create_default_water
AFTER INSERT ON world_terrain_layers
FOR EACH ROW EXECUTE FUNCTION create_default_terrain_layer_water();
