-- Runtime ownership lease lookup and expiry recovery.
-- The lease and epoch columns were introduced with world_instances in migration 014.
CREATE INDEX world_instances_runtime_lease_expiry_idx
    ON world_instances(runtime_lease_expires_at)
    WHERE runtime_owner_id IS NOT NULL;
