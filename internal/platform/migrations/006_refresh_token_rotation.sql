-- Opaque refresh tokens are stored only as SHA-256 digests. Each login creates
-- an isolated token family tied to one first-party access session.
CREATE TABLE IF NOT EXISTS session_refresh_tokens (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    session_id UUID NOT NULL REFERENCES user_sessions(id) ON DELETE CASCADE,
    family_id UUID NOT NULL,
    token_hash BYTEA NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    replaced_by_hash BYTEA,
    CONSTRAINT session_refresh_token_hash_length CHECK (octet_length(token_hash) = 32),
    CONSTRAINT session_refresh_replacement_hash_length CHECK (replaced_by_hash IS NULL OR octet_length(replaced_by_hash) = 32),
    CONSTRAINT session_refresh_expiry_after_creation CHECK (expires_at > created_at)
);
CREATE INDEX IF NOT EXISTS session_refresh_family_idx ON session_refresh_tokens(family_id);
CREATE INDEX IF NOT EXISTS session_refresh_session_idx ON session_refresh_tokens(session_id);
