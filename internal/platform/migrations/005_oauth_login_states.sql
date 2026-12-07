-- One-time OAuth authorization transactions. Raw state and nonce are never persisted.
CREATE TABLE IF NOT EXISTS oauth_login_states (
    state_hash BYTEA PRIMARY KEY,
    provider_key TEXT NOT NULL,
    nonce_hash BYTEA NOT NULL,
    pkce_verifier TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT oauth_login_state_hash_length CHECK (octet_length(state_hash) = 32),
    CONSTRAINT oauth_login_nonce_hash_length CHECK (octet_length(nonce_hash) = 32),
    CONSTRAINT oauth_login_expiry_after_creation CHECK (expires_at > created_at)
);

CREATE INDEX IF NOT EXISTS oauth_login_states_expiry_idx
    ON oauth_login_states(expires_at);
