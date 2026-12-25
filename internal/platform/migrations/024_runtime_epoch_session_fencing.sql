-- Bind runtime sessions and recovery artifacts to the instance generation.
-- Existing rows are attached to the instance's current epoch during rollout.
ALTER TABLE world_sessions
    ADD COLUMN runtime_epoch BIGINT NOT NULL DEFAULT 1 CHECK (runtime_epoch > 0);

UPDATE world_sessions s
SET runtime_epoch = i.runtime_epoch
FROM world_instances i
WHERE i.id = s.instance_id;

ALTER TABLE world_session_tickets
    ADD COLUMN runtime_epoch BIGINT NOT NULL DEFAULT 1 CHECK (runtime_epoch > 0);

UPDATE world_session_tickets t
SET runtime_epoch = s.runtime_epoch
FROM world_sessions s
WHERE s.id = t.session_id;

ALTER TABLE world_session_checkpoints
    ADD COLUMN runtime_epoch BIGINT NOT NULL DEFAULT 1 CHECK (runtime_epoch > 0);

UPDATE world_session_checkpoints c
SET runtime_epoch = s.runtime_epoch
FROM world_sessions s
WHERE s.id = c.session_id;

CREATE INDEX world_session_tickets_runtime_epoch_idx
    ON world_session_tickets(instance_id, runtime_epoch, expires_at)
    WHERE consumed_at IS NULL AND revoked_at IS NULL;
