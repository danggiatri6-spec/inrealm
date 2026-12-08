-- Each InRealm process has an independent cursor over the shared durable event log.
-- This is deliberately not a shared consumer group: every process must fan out
-- the same event to the WebSocket clients connected to that process.
CREATE TABLE world_runtime_dispatch_cursors (
    node_id TEXT NOT NULL CHECK (length(node_id) BETWEEN 1 AND 128),
    instance_id UUID NOT NULL REFERENCES world_instances(id) ON DELETE CASCADE,
    last_sequence BIGINT NOT NULL DEFAULT 0 CHECK (last_sequence >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (node_id, instance_id)
);

CREATE INDEX world_runtime_dispatch_cursors_updated_idx
    ON world_runtime_dispatch_cursors(updated_at);
