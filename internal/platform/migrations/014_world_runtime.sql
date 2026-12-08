-- InRealm shared world runtime persistence foundation.
-- Movement frames remain ephemeral; entity changes and recovery cursors are durable.

ALTER TABLE world_scene_packages
    ADD CONSTRAINT world_scene_packages_id_world_unique UNIQUE (id, world_id);

CREATE TABLE world_instances (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    scene_package_id UUID NOT NULL,
    room_key TEXT NOT NULL DEFAULT 'main'
        CHECK (room_key ~ '^[a-z0-9][a-z0-9_-]{0,63}$'),
    status TEXT NOT NULL DEFAULT 'starting'
        CHECK (status IN ('starting', 'running', 'sleeping', 'stopping', 'failed')),
    runtime_epoch BIGINT NOT NULL DEFAULT 1 CHECK (runtime_epoch > 0),
    runtime_owner_id TEXT,
    runtime_lease_expires_at TIMESTAMPTZ,
    last_event_sequence BIGINT NOT NULL DEFAULT 0 CHECK (last_event_sequence >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at TIMESTAMPTZ,
    last_activity_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT world_instances_scene_world_fk
        FOREIGN KEY (scene_package_id, world_id)
        REFERENCES world_scene_packages(id, world_id) ON DELETE RESTRICT,
    CONSTRAINT world_instances_room_unique
        UNIQUE (world_id, scene_package_id, room_key),
    CONSTRAINT world_instances_id_scene_unique
        UNIQUE (id, scene_package_id),
    CONSTRAINT world_instances_id_world_unique
        UNIQUE (id, world_id),
    CONSTRAINT world_instances_lease_pair
        CHECK ((runtime_owner_id IS NULL) = (runtime_lease_expires_at IS NULL))
);

CREATE INDEX world_instances_status_activity_idx
    ON world_instances(status, last_activity_at);

CREATE TABLE world_sessions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    instance_id UUID NOT NULL,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'suspended', 'left', 'revoked')),
    joined_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    lease_expires_at TIMESTAMPTZ NOT NULL,
    last_client_input_seq BIGINT NOT NULL DEFAULT 0 CHECK (last_client_input_seq >= 0),
    last_ack_server_sequence BIGINT NOT NULL DEFAULT 0 CHECK (last_ack_server_sequence >= 0),
    client_build TEXT NOT NULL DEFAULT '',
    protocol_version INTEGER NOT NULL CHECK (protocol_version > 0),
    CONSTRAINT world_sessions_instance_world_fk
        FOREIGN KEY (instance_id, world_id)
        REFERENCES world_instances(id, world_id) ON DELETE CASCADE,
    CONSTRAINT world_sessions_id_user_world_instance_unique
        UNIQUE (id, user_id, world_id, instance_id),
    CONSTRAINT world_sessions_id_instance_unique
        UNIQUE (id, instance_id),
    CONSTRAINT world_sessions_lease_after_join
        CHECK (lease_expires_at > joined_at)
);

CREATE UNIQUE INDEX world_sessions_one_live_user_per_instance_idx
    ON world_sessions(instance_id, user_id)
    WHERE status IN ('active', 'suspended');

CREATE INDEX world_sessions_active_lease_idx
    ON world_sessions(instance_id, lease_expires_at)
    WHERE status IN ('active', 'suspended');

CREATE TABLE world_session_tickets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    token_hash BYTEA NOT NULL UNIQUE,
    session_id UUID NOT NULL,
    user_id UUID NOT NULL,
    world_id UUID NOT NULL,
    instance_id UUID NOT NULL,
    protocol_version INTEGER NOT NULL CHECK (protocol_version > 0),
    expires_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT world_session_tickets_hash_length CHECK (octet_length(token_hash) = 32),
    CONSTRAINT world_session_tickets_expiry CHECK (expires_at > created_at),
    CONSTRAINT world_session_tickets_session_fk
        FOREIGN KEY (session_id, user_id, world_id, instance_id)
        REFERENCES world_sessions(id, user_id, world_id, instance_id) ON DELETE CASCADE
);

CREATE INDEX world_session_tickets_expiry_idx
    ON world_session_tickets(expires_at)
    WHERE consumed_at IS NULL AND revoked_at IS NULL;

CREATE TABLE world_session_checkpoints (
    session_id UUID PRIMARY KEY,
    instance_id UUID NOT NULL REFERENCES world_instances(id) ON DELETE CASCADE,
    scene_package_id UUID NOT NULL REFERENCES world_scene_packages(id) ON DELETE RESTRICT,
    position_x DOUBLE PRECISION NOT NULL,
    position_y DOUBLE PRECISION NOT NULL,
    position_z DOUBLE PRECISION NOT NULL,
    rotation_x DOUBLE PRECISION NOT NULL DEFAULT 0,
    rotation_y DOUBLE PRECISION NOT NULL DEFAULT 0,
    rotation_z DOUBLE PRECISION NOT NULL DEFAULT 0,
    rotation_w DOUBLE PRECISION NOT NULL DEFAULT 1,
    velocity_x DOUBLE PRECISION NOT NULL DEFAULT 0,
    velocity_y DOUBLE PRECISION NOT NULL DEFAULT 0,
    velocity_z DOUBLE PRECISION NOT NULL DEFAULT 0,
    grounded BOOLEAN NOT NULL DEFAULT false,
    checkpointed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT world_session_checkpoints_session_fk
        FOREIGN KEY (session_id, instance_id) REFERENCES world_sessions(id, instance_id) ON DELETE CASCADE,
    CONSTRAINT world_session_checkpoints_scene_fk
        FOREIGN KEY (instance_id, scene_package_id) REFERENCES world_instances(id, scene_package_id) ON DELETE CASCADE,
    CONSTRAINT world_session_checkpoints_finite_bounds
        CHECK (
            position_x BETWEEN -1000000 AND 1000000 AND
            position_y BETWEEN -1000000 AND 1000000 AND
            position_z BETWEEN -1000000 AND 1000000 AND
            rotation_x BETWEEN -1 AND 1 AND rotation_y BETWEEN -1 AND 1 AND
            rotation_z BETWEEN -1 AND 1 AND rotation_w BETWEEN -1 AND 1 AND
            velocity_x BETWEEN -10000 AND 10000 AND
            velocity_y BETWEEN -10000 AND 10000 AND
            velocity_z BETWEEN -10000 AND 10000
        )
);

CREATE TABLE world_entities (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    instance_id UUID NOT NULL,
    owner_user_id UUID REFERENCES users(id) ON DELETE SET NULL,
    asset_id UUID,
    entity_type TEXT NOT NULL CHECK (length(entity_type) BETWEEN 1 AND 64),
    transform JSONB NOT NULL CHECK (jsonb_typeof(transform) = 'object'),
    components JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(components) = 'object'),
    permissions JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(permissions) = 'object'),
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ,
    CONSTRAINT world_entities_instance_world_fk
        FOREIGN KEY (instance_id, world_id)
        REFERENCES world_instances(id, world_id) ON DELETE CASCADE,
    CONSTRAINT world_entities_id_instance_unique
        UNIQUE (id, instance_id)
);

CREATE INDEX world_entities_instance_active_idx
    ON world_entities(instance_id, id)
    WHERE deleted_at IS NULL;

CREATE TABLE world_instance_events (
    instance_id UUID NOT NULL REFERENCES world_instances(id) ON DELETE CASCADE,
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    event_id UUID NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    op_id UUID,
    event_type TEXT NOT NULL CHECK (length(event_type) BETWEEN 1 AND 80),
    actor_user_id UUID REFERENCES users(id) ON DELETE SET NULL,
    entity_id UUID,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload) = 'object'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (instance_id, sequence)
);

CREATE UNIQUE INDEX world_instance_events_op_id_unique_idx
    ON world_instance_events(instance_id, op_id)
    WHERE op_id IS NOT NULL;

CREATE INDEX world_instance_events_created_idx
    ON world_instance_events(instance_id, created_at);

CREATE TABLE world_instance_snapshots (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    instance_id UUID NOT NULL REFERENCES world_instances(id) ON DELETE CASCADE,
    through_sequence BIGINT NOT NULL CHECK (through_sequence >= 0),
    snapshot_format_version INTEGER NOT NULL CHECK (snapshot_format_version > 0),
    snapshot_payload JSONB NOT NULL CHECK (jsonb_typeof(snapshot_payload) = 'object'),
    payload_sha256 TEXT NOT NULL CHECK (payload_sha256 ~ '^[0-9a-f]{64}$'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (instance_id, through_sequence)
);

CREATE INDEX world_instance_snapshots_latest_idx
    ON world_instance_snapshots(instance_id, through_sequence DESC);


-- Shared room audio is durable room state, independent of SL voice/IM.
-- The backend stores the URL and playback cursor but never fetches or proxies media.
CREATE TABLE world_instance_audio_state (
    instance_id UUID PRIMARY KEY REFERENCES world_instances(id) ON DELETE CASCADE,
    audio_url TEXT NOT NULL DEFAULT ''
        CHECK (octet_length(audio_url) <= 2048 AND audio_url !~ '[[:cntrl:]]'),
    playing BOOLEAN NOT NULL DEFAULT false,
    seek_ms BIGINT NOT NULL DEFAULT 0 CHECK (seek_ms >= 0),
    volume DOUBLE PRECISION NOT NULL DEFAULT 0.7 CHECK (volume >= 0 AND volume <= 1),
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_by_user_id UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT world_instance_audio_https_only
        CHECK (audio_url = '' OR audio_url ~ '^https://'),
    CONSTRAINT world_instance_audio_silent_cursor
        CHECK (audio_url <> '' OR (playing = false AND seek_ms = 0))
);
