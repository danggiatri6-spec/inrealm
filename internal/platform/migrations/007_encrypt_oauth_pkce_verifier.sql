-- Outstanding authorization transactions are short-lived and cannot be migrated
-- safely without the deployment encryption key. Invalidate them during rollout.
DELETE FROM oauth_login_states;

ALTER TABLE oauth_login_states
    DROP COLUMN pkce_verifier,
    ADD COLUMN pkce_verifier_encrypted BYTEA NOT NULL;

COMMENT ON COLUMN oauth_login_states.pkce_verifier_encrypted IS
    'Versioned AES-256-GCM envelope; encryption key is supplied by deployment secret configuration.';
