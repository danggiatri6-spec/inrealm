-- Idempotent, ordered ledger for provider-verified subscription webhook events.
ALTER TABLE world_subscriptions
    ADD COLUMN IF NOT EXISTS last_provider_event_at TIMESTAMPTZ;

CREATE TABLE IF NOT EXISTS world_billing_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    provider TEXT NOT NULL CHECK (length(provider) BETWEEN 1 AND 40),
    provider_event_id TEXT NOT NULL CHECK (length(provider_event_id) BETWEEN 1 AND 200),
    event_type TEXT NOT NULL CHECK (length(event_type) BETWEEN 1 AND 120),
    payload_sha256 TEXT NOT NULL CHECK (payload_sha256 ~ '^[0-9a-f]{64}$'),
    provider_created_at TIMESTAMPTZ NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider, provider_event_id)
);
CREATE INDEX IF NOT EXISTS world_billing_events_processed_idx
    ON world_billing_events(processed_at);
