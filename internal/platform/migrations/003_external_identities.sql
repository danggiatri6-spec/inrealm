-- Multiple verified external identities may be linked to one InRealm user.
-- Identity linking is explicit: email equality is never used to link accounts.

CREATE TABLE IF NOT EXISTS external_identities (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    provider_subject TEXT NOT NULL,
    email TEXT,
    email_verified BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider, provider_subject)
);

CREATE INDEX IF NOT EXISTS external_identities_user_id_idx
    ON external_identities(user_id);

-- Preserve any legacy provider associations without asserting email verification.
INSERT INTO external_identities(user_id, provider, provider_subject, email, email_verified)
SELECT id, identity_provider, provider_subject, email, FALSE
FROM users
WHERE provider_subject IS NOT NULL AND provider_subject <> ''
ON CONFLICT (provider, provider_subject) DO NOTHING;

-- The legacy single-provider columns on users are retained temporarily for
-- compatibility with the first schema revision. New code uses external_identities.
