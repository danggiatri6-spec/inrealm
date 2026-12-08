-- First-party username/password accounts for native Viewer and web clients.
-- Existing OIDC users remain valid; email is optional for password-only accounts.
ALTER TABLE users ALTER COLUMN email DROP NOT NULL;

CREATE TABLE IF NOT EXISTS password_credentials (
    user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    username TEXT NOT NULL,
    username_key TEXT NOT NULL UNIQUE,
    password_hash BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT password_credentials_username_format
        CHECK (username ~ '^[A-Za-z0-9_]{3,32}$'),
    CONSTRAINT password_credentials_username_key_format
        CHECK (username_key ~ '^[a-z0-9_]{3,32}$')
);

CREATE INDEX IF NOT EXISTS password_credentials_username_lookup_idx
    ON password_credentials(username_key);
