-- Native OAuth 2.0 Device Authorization Grant (RFC 8628).
-- Raw device_code and user_code values are returned once and never persisted.
CREATE TABLE IF NOT EXISTS device_authorizations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id TEXT NOT NULL,
    device_code_hash BYTEA NOT NULL UNIQUE,
    user_code_hash BYTEA NOT NULL UNIQUE,
    status TEXT NOT NULL DEFAULT 'pending',
    user_id UUID REFERENCES users(id) ON DELETE CASCADE,
    interval_seconds INTEGER NOT NULL DEFAULT 5,
    last_polled_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    approved_at TIMESTAMPTZ,
    consumed_at TIMESTAMPTZ,
    expires_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT device_authorization_client_id_length CHECK (length(client_id) BETWEEN 1 AND 128),
    CONSTRAINT device_authorization_device_hash_length CHECK (octet_length(device_code_hash) = 32),
    CONSTRAINT device_authorization_user_hash_length CHECK (octet_length(user_code_hash) = 32),
    CONSTRAINT device_authorization_status CHECK (status IN ('pending', 'approved', 'denied', 'consumed', 'expired')),
    CONSTRAINT device_authorization_interval CHECK (interval_seconds BETWEEN 5 AND 1800),
    CONSTRAINT device_authorization_approval_binding CHECK (
        (status IN ('approved', 'consumed') AND user_id IS NOT NULL AND approved_at IS NOT NULL)
        OR status NOT IN ('approved', 'consumed')
    ),
    CONSTRAINT device_authorization_expiry_after_creation CHECK (expires_at > created_at)
);
CREATE INDEX IF NOT EXISTS device_authorizations_expiry_idx ON device_authorizations(expires_at);

-- Rate-limit user-code verification attempts by the actual TCP peer address.
-- Only a digest of the address is retained; old windows are periodically pruned.
CREATE TABLE IF NOT EXISTS device_authorization_attempt_limits (
    peer_hash BYTEA PRIMARY KEY,
    window_started_at TIMESTAMPTZ NOT NULL,
    attempts INTEGER NOT NULL,
    CONSTRAINT device_authorization_peer_hash_length CHECK (octet_length(peer_hash) = 32),
    CONSTRAINT device_authorization_attempts_positive CHECK (attempts > 0)
);

ALTER TABLE oauth_login_states
    ADD COLUMN IF NOT EXISTS device_authorization_id UUID
    REFERENCES device_authorizations(id) ON DELETE CASCADE;
