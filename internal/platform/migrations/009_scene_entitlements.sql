-- Scene package access policy: public-to-world packages need no separate grant.
ALTER TABLE world_scene_packages
    ADD COLUMN IF NOT EXISTS access_policy TEXT NOT NULL DEFAULT 'world_access'
    CHECK (access_policy IN ('world_access', 'entitlement'));

-- Subscription records and per-scene access grants.
-- Billing providers must be verified server-to-server before subscription rows are changed.
CREATE TABLE IF NOT EXISTS world_subscriptions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    world_id UUID NOT NULL REFERENCES worlds(id) ON DELETE CASCADE,
    provider TEXT NOT NULL CHECK (length(provider) BETWEEN 1 AND 40),
    provider_subscription_id TEXT NOT NULL CHECK (length(provider_subscription_id) BETWEEN 1 AND 200),
    plan_code TEXT NOT NULL CHECK (plan_code ~ '^[a-z0-9][a-z0-9_-]{0,63}$'),
    status TEXT NOT NULL CHECK (status IN ('trialing', 'active', 'past_due', 'canceled', 'expired')),
    current_period_start TIMESTAMPTZ NOT NULL,
    current_period_end TIMESTAMPTZ NOT NULL,
    cancel_at_period_end BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider, provider_subscription_id),
    CHECK (current_period_end > current_period_start)
);
CREATE INDEX IF NOT EXISTS world_subscriptions_user_world_idx
    ON world_subscriptions(user_id, world_id, status, current_period_end);

CREATE TABLE IF NOT EXISTS world_scene_entitlements (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    scene_package_id UUID NOT NULL REFERENCES world_scene_packages(id) ON DELETE CASCADE,
    source_type TEXT NOT NULL CHECK (source_type IN ('subscription', 'purchase', 'owner_grant', 'promotion')),
    source_reference TEXT NOT NULL CHECK (length(source_reference) BETWEEN 1 AND 200),
    subscription_id UUID REFERENCES world_subscriptions(id) ON DELETE CASCADE,
    starts_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    granted_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (expires_at IS NULL OR expires_at > starts_at),
    CHECK ((source_type = 'subscription') = (subscription_id IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS world_scene_entitlements_source_idx
    ON world_scene_entitlements(user_id, scene_package_id, source_type, source_reference);
CREATE INDEX IF NOT EXISTS world_scene_entitlements_active_idx
    ON world_scene_entitlements(user_id, scene_package_id, starts_at, expires_at)
    WHERE revoked_at IS NULL;
