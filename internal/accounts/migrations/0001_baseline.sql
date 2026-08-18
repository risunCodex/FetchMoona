-- ── 1: Users (merged console_users + accounts) ───────────────────────
CREATE TABLE IF NOT EXISTS users (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email           TEXT UNIQUE NOT NULL CHECK (email ~* '^[^\s@]+@[^\s@]+\.[^\s@]+$'),
    username        TEXT UNIQUE NOT NULL CHECK (char_length(username) BETWEEN 3 AND 32),
    password_hash   TEXT NOT NULL,
    role            TEXT NOT NULL DEFAULT 'user' CHECK (role IN ('user', 'admin')),
    plan            TEXT NOT NULL DEFAULT 'free' CHECK (plan IN ('free', 'premium', 'max')),
    daily_quota_limit INTEGER NOT NULL DEFAULT 25 CHECK (daily_quota_limit > 0),
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended', 'banned')),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ── 2: User API keys ─────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS user_oauth_identities (
    provider      TEXT NOT NULL CHECK (char_length(provider) BETWEEN 1 AND 32),
    subject       TEXT NOT NULL CHECK (char_length(subject) BETWEEN 1 AND 255),
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email_snapshot TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, subject),
    UNIQUE (provider, user_id)
);

CREATE TABLE IF NOT EXISTS user_api_keys (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    key_hash            CHAR(64) NOT NULL UNIQUE,
    name                TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    scopes              JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(scopes) = 'array'),
    rate_limit_override JSONB,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at        TIMESTAMPTZ,
    revoked_at          TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS user_api_keys_active_user_idx
    ON user_api_keys(user_id) WHERE revoked_at IS NULL;

-- ── 3: User usage (6-hour rolling window, replaces user_daily_usage) ──
CREATE TABLE IF NOT EXISTS user_usage (
    user_id       UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    web_used      INTEGER NOT NULL DEFAULT 0 CHECK (web_used >= 0),
    telegram_used INTEGER NOT NULL DEFAULT 0 CHECK (telegram_used >= 0),
    api_used      INTEGER NOT NULL DEFAULT 0 CHECK (api_used >= 0),
    window_start  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ── 4: Guest usage (6-hour rolling window, replaces guest_daily_usage) ──
CREATE TABLE IF NOT EXISTS guest_usage (
    channel       TEXT NOT NULL CHECK (channel IN ('web', 'telegram', 'api')),
    identity_hash CHAR(64) NOT NULL CHECK (identity_hash ~ '^[0-9a-f]{64}$'),
    used          INTEGER NOT NULL DEFAULT 0 CHECK (used >= 0),
    window_start  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (channel, identity_hash)
);

-- ── 5: Telegram identities (user_id FK) ───────────────────────────────
CREATE TABLE IF NOT EXISTS telegram_identities (
    telegram_id       BIGINT PRIMARY KEY,
    user_id           UUID REFERENCES users(id) ON DELETE SET NULL,
    chat_id           BIGINT NOT NULL,
    username_snapshot TEXT,
    language          TEXT NOT NULL DEFAULT 'id' CHECK (language IN ('id', 'en')),
    hide_quote        BOOLEAN NOT NULL DEFAULT TRUE,
    status            TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'banned')),
    linked_at         TIMESTAMPTZ,
    unlinked_at       TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS telegram_identities_active_user_idx
    ON telegram_identities(user_id) WHERE user_id IS NOT NULL AND unlinked_at IS NULL;

-- ── 6: Telegram link codes (user_id FK) ───────────────────────────────
CREATE TABLE IF NOT EXISTS telegram_link_codes (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    code_hash           CHAR(64) NOT NULL UNIQUE,
    expires_at          TIMESTAMPTZ NOT NULL,
    consumed_at         TIMESTAMPTZ,
    consumed_telegram_id BIGINT,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS telegram_link_codes_pending_expiry_idx
    ON telegram_link_codes(expires_at) WHERE consumed_at IS NULL;

-- ── 7: Durable Telegram callback capabilities ────────────────────────
CREATE TABLE IF NOT EXISTS telegram_callback_actions (
    token          TEXT PRIMARY KEY CHECK (char_length(token) BETWEEN 8 AND 128),
    telegram_id    BIGINT NOT NULL,
    action         JSONB NOT NULL CHECK (jsonb_typeof(action) = 'object'),
    state          TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'processing')),
    expires_at     TIMESTAMPTZ NOT NULL,
    consumed_at    TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS telegram_callback_actions_expiry_idx
    ON telegram_callback_actions(expires_at) WHERE state = 'pending';

-- ── Usage events ─────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS usage_events (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    occurred_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    user_id           UUID REFERENCES users(id) ON DELETE SET NULL,
    api_key_id        UUID REFERENCES user_api_keys(id) ON DELETE SET NULL,
    telegram_id       BIGINT,
    channel           TEXT NOT NULL CHECK (channel IN ('web', 'telegram', 'api')),
    operation         TEXT NOT NULL,
    cost              INTEGER NOT NULL DEFAULT 0 CHECK (cost >= 0),
    outcome           TEXT NOT NULL CHECK (outcome IN ('allowed', 'denied', 'failed')),
    response_status   SMALLINT,
    request_id        TEXT,
    route             TEXT,
    ip_prefix         INET,
    user_agent_hash   CHAR(64),
    user_agent_family TEXT,
    origin            TEXT,
    fetch_site        TEXT,
    risk_flags        JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(risk_flags) = 'array'),
    metadata          JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object')
);
CREATE INDEX IF NOT EXISTS usage_events_user_time_idx ON usage_events(user_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS usage_events_telegram_time_idx ON usage_events(telegram_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS usage_events_ip_time_idx ON usage_events(ip_prefix, occurred_at DESC);

-- ── 8: Audit events (single actor_user_id, no separate console_user) ──
CREATE TABLE IF NOT EXISTS audit_events (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    occurred_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor_user_id     UUID REFERENCES users(id) ON DELETE SET NULL,
    actor_kind        TEXT NOT NULL CHECK (actor_kind IN ('user', 'system', 'telegram_user')),
    target_user_id    UUID REFERENCES users(id) ON DELETE SET NULL,
    action            TEXT NOT NULL,
    reason            TEXT,
    metadata          JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object')
);
CREATE INDEX IF NOT EXISTS audit_events_target_time_idx ON audit_events(target_user_id, occurred_at DESC);

-- ── 9: Runtime tasks (user_id FK) ─────────────────────────────────────
CREATE TABLE IF NOT EXISTS runtime_tasks (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      UUID REFERENCES users(id) ON DELETE SET NULL,
    channel      TEXT NOT NULL CHECK (channel IN ('web', 'telegram', 'api')),
    operation    TEXT NOT NULL,
    status       TEXT NOT NULL,
    safe_label   TEXT,
    retry_count  INTEGER NOT NULL DEFAULT 0 CHECK (retry_count >= 0),
    failure_code TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at   TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    version      BIGINT NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS runtime_tasks_operator_recent_idx
    ON runtime_tasks (created_at DESC);
CREATE INDEX IF NOT EXISTS runtime_tasks_user_recent_idx
    ON runtime_tasks (user_id, created_at DESC)
    WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS runtime_tasks_status_idx
    ON runtime_tasks (status, created_at DESC);

-- Ensure additive columns/indexes exist on upgraded databases that predate API keys.
-- CREATE TABLE IF NOT EXISTS is a no-op on old usage_events, so indexes that need
-- api_key_id MUST run only after the additive ALTER TABLE below.
ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS api_key_id UUID REFERENCES user_api_keys(id) ON DELETE SET NULL;
ALTER TABLE telegram_identities ADD COLUMN IF NOT EXISTS hide_quote BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE telegram_identities ALTER COLUMN hide_quote SET DEFAULT TRUE;
CREATE INDEX IF NOT EXISTS usage_events_key_time_idx ON usage_events(api_key_id, occurred_at DESC);

-- ── 10: Runtime events (user_id via task) ─────────────────────────────
CREATE TABLE IF NOT EXISTS runtime_events (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id      UUID REFERENCES runtime_tasks(id) ON DELETE CASCADE,
    user_id      UUID REFERENCES users(id) ON DELETE SET NULL,
    event_type   TEXT NOT NULL,
    severity     TEXT NOT NULL CHECK (severity IN ('info', 'warning', 'error')),
    safe_detail  TEXT,
    occurred_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS runtime_events_recent_idx ON runtime_events (occurred_at DESC);
CREATE INDEX IF NOT EXISTS runtime_events_task_idx ON runtime_events (task_id, occurred_at DESC);

-- ── Normalize legacy plan naming ─────────────────────────────────────
DO $$
DECLARE constraint_name TEXT;
BEGIN
    FOR constraint_name IN SELECT conname FROM pg_constraint
        WHERE conrelid = 'users'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) ILIKE '%plan%'
    LOOP EXECUTE format('ALTER TABLE users DROP CONSTRAINT %I', constraint_name); END LOOP;
END;
$$;
UPDATE users SET plan = 'max' WHERE plan = 'custom';
ALTER TABLE users ADD CONSTRAINT users_plan_check CHECK (plan IN ('free', 'premium', 'max'));
DO $$
DECLARE item RECORD;
BEGIN
    FOR item IN SELECT conrelid::regclass AS table_name, conname FROM pg_constraint
        WHERE contype = 'c' AND conrelid IN ('usage_events'::regclass, 'runtime_tasks'::regclass)
        AND (pg_get_constraintdef(oid) ILIKE '%channel%')
    LOOP EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', item.table_name, item.conname); END LOOP;
END;
$$;
ALTER TABLE usage_events ADD CONSTRAINT usage_events_channel_check CHECK (channel IN ('web', 'telegram', 'api'));
ALTER TABLE runtime_tasks ADD CONSTRAINT runtime_tasks_channel_check CHECK (channel IN ('web', 'telegram', 'api'));

CREATE OR REPLACE FUNCTION user_platform_set_updated_at() RETURNS trigger AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ── Per-table triggers ───────────────────────────────────────────────
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'users'::regclass AND tgname = 'users_set_updated_at') THEN
        CREATE TRIGGER users_set_updated_at BEFORE UPDATE ON users
        FOR EACH ROW EXECUTE FUNCTION user_platform_set_updated_at();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'telegram_identities'::regclass AND tgname = 'telegram_identities_set_updated_at') THEN
        CREATE TRIGGER telegram_identities_set_updated_at BEFORE UPDATE ON telegram_identities
        FOR EACH ROW EXECUTE FUNCTION user_platform_set_updated_at();
    END IF;
END;
$$;
