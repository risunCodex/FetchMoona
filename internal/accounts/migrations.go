package accounts

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

const migrationSQL = `
CREATE TABLE IF NOT EXISTS account_entitlement_policies (
    plan TEXT PRIMARY KEY CHECK (plan IN ('free', 'premium', 'custom')),
    daily_quota_limit INTEGER NOT NULL CHECK (daily_quota_limit > 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO account_entitlement_policies (plan, daily_quota_limit)
VALUES ('free', 25), ('premium', 500), ('custom', 5000)
ON CONFLICT (plan) DO NOTHING;

CREATE TABLE IF NOT EXISTS accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    console_user_id UUID NOT NULL UNIQUE REFERENCES console_users(id) ON DELETE RESTRICT,
    plan TEXT NOT NULL DEFAULT 'free' CHECK (plan IN ('free', 'premium', 'custom')),
    daily_quota_limit INTEGER NOT NULL DEFAULT 25 CHECK (daily_quota_limit > 0),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended', 'banned')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS account_api_keys (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    key_hash CHAR(64) NOT NULL UNIQUE,
    name TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    scopes JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(scopes) = 'array'),
    rate_limit_override JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS account_api_keys_active_account_idx
    ON account_api_keys(account_id) WHERE revoked_at IS NULL;

CREATE TABLE IF NOT EXISTS account_daily_usage (
    account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    usage_date DATE NOT NULL,
    total_used INTEGER NOT NULL DEFAULT 0 CHECK (total_used >= 0),
    web_used INTEGER NOT NULL DEFAULT 0 CHECK (web_used >= 0),
    telegram_used INTEGER NOT NULL DEFAULT 0 CHECK (telegram_used >= 0),
    api_used INTEGER NOT NULL DEFAULT 0 CHECK (api_used >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, usage_date),
    CHECK (total_used = web_used + telegram_used + api_used)
);

CREATE TABLE IF NOT EXISTS guest_quota_policies (
    channel TEXT PRIMARY KEY CHECK (channel IN ('web', 'telegram', 'api')),
    plan TEXT NOT NULL DEFAULT 'guest',
    daily_quota_limit INTEGER NOT NULL CHECK (daily_quota_limit > 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO guest_quota_policies (channel, plan, daily_quota_limit)
VALUES ('web', 'guest', 20), ('api', 'guest', 20), ('telegram', 'guest', 20)
ON CONFLICT (channel) DO NOTHING;

CREATE TABLE IF NOT EXISTS guest_daily_usage (
    channel TEXT NOT NULL REFERENCES guest_quota_policies(channel) ON DELETE RESTRICT,
    identity_hash CHAR(64) NOT NULL CHECK (identity_hash ~ '^[0-9a-f]{64}$'),
    usage_date DATE NOT NULL,
    used INTEGER NOT NULL DEFAULT 0 CHECK (used >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (channel, identity_hash, usage_date)
);

CREATE TABLE IF NOT EXISTS telegram_identities (
    telegram_id BIGINT PRIMARY KEY,
    account_id UUID REFERENCES accounts(id) ON DELETE SET NULL,
    chat_id BIGINT NOT NULL,
    username_snapshot TEXT,
    language TEXT NOT NULL DEFAULT 'id' CHECK (language IN ('id', 'en')),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'banned')),
    linked_at TIMESTAMPTZ,
    unlinked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS telegram_identities_active_account_idx
    ON telegram_identities(account_id) WHERE account_id IS NOT NULL AND unlinked_at IS NULL;

CREATE TABLE IF NOT EXISTS telegram_link_codes (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    code_hash CHAR(64) NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    consumed_telegram_id BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS telegram_link_codes_pending_expiry_idx
    ON telegram_link_codes(expires_at) WHERE consumed_at IS NULL;

CREATE TABLE IF NOT EXISTS usage_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    account_id UUID REFERENCES accounts(id) ON DELETE SET NULL,
    api_key_id UUID REFERENCES account_api_keys(id) ON DELETE SET NULL,
    telegram_id BIGINT,
    channel TEXT NOT NULL CHECK (channel IN ('web', 'telegram', 'api')),
    operation TEXT NOT NULL,
    cost INTEGER NOT NULL DEFAULT 0 CHECK (cost >= 0),
    outcome TEXT NOT NULL CHECK (outcome IN ('allowed', 'denied', 'failed')),
    response_status SMALLINT,
    request_id TEXT,
    route TEXT,
    ip_prefix INET,
    user_agent_hash CHAR(64),
    user_agent_family TEXT,
    origin TEXT,
    fetch_site TEXT,
    risk_flags JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(risk_flags) = 'array'),
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object')
);
CREATE INDEX IF NOT EXISTS usage_events_account_time_idx ON usage_events(account_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS usage_events_key_time_idx ON usage_events(api_key_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS usage_events_telegram_time_idx ON usage_events(telegram_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS usage_events_ip_time_idx ON usage_events(ip_prefix, occurred_at DESC);

-- Account/API-key cooldowns are intentionally absent. Allowance exhaustion
-- plus explicit concurrency/resource bounds are the only billable-work gates.
-- These drops clean up deployments that ran the retired cooldown experiment.
DROP TABLE IF EXISTS risk_events;
DROP TABLE IF EXISTS risk_cooldowns;

CREATE TABLE IF NOT EXISTS audit_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor_account_id UUID REFERENCES accounts(id) ON DELETE SET NULL,
    actor_console_user_id UUID REFERENCES console_users(id) ON DELETE SET NULL,
    actor_kind TEXT NOT NULL CHECK (actor_kind IN ('console_user', 'system', 'telegram_user')),
    target_account_id UUID REFERENCES accounts(id) ON DELETE SET NULL,
    action TEXT NOT NULL,
    reason TEXT,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object')
);
CREATE INDEX IF NOT EXISTS audit_events_target_time_idx ON audit_events(target_account_id, occurred_at DESC);

CREATE OR REPLACE FUNCTION account_platform_set_updated_at() RETURNS trigger AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'accounts'::regclass AND tgname = 'accounts_set_updated_at') THEN
        CREATE TRIGGER accounts_set_updated_at BEFORE UPDATE ON accounts
        FOR EACH ROW EXECUTE FUNCTION account_platform_set_updated_at();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'telegram_identities'::regclass AND tgname = 'telegram_identities_set_updated_at') THEN
        CREATE TRIGGER telegram_identities_set_updated_at BEFORE UPDATE ON telegram_identities
        FOR EACH ROW EXECUTE FUNCTION account_platform_set_updated_at();
    END IF;
END;
$$;

CREATE TABLE IF NOT EXISTS runtime_tasks (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id UUID REFERENCES accounts(id) ON DELETE SET NULL,
    channel TEXT NOT NULL CHECK (channel IN ('web', 'api', 'telegram')),
    operation TEXT NOT NULL,
    status TEXT NOT NULL,
    safe_label TEXT,
    retry_count INTEGER NOT NULL DEFAULT 0 CHECK (retry_count >= 0),
    failure_code TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    version BIGINT NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS runtime_tasks_operator_recent_idx
    ON runtime_tasks (created_at DESC);
CREATE INDEX IF NOT EXISTS runtime_tasks_account_recent_idx
    ON runtime_tasks (account_id, created_at DESC)
    WHERE account_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS runtime_tasks_status_idx
    ON runtime_tasks (status, created_at DESC);

CREATE TABLE IF NOT EXISTS runtime_events (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id UUID REFERENCES runtime_tasks(id) ON DELETE CASCADE,
    account_id UUID REFERENCES accounts(id) ON DELETE SET NULL,
    event_type TEXT NOT NULL,
    severity TEXT NOT NULL CHECK (severity IN ('info', 'warning', 'error')),
    safe_detail TEXT,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS runtime_events_recent_idx ON runtime_events (occurred_at DESC);
CREATE INDEX IF NOT EXISTS runtime_events_task_idx ON runtime_events (task_id, occurred_at DESC);
`

// RunMigrations applies the additive account schema and backfills accounts for
// pre-existing Console users. It deliberately never creates console_users.
func (s *Store) RunMigrations(ctx context.Context) error {
	if s == nil || s.pool == nil {
		return fmt.Errorf("accounts: migration requires an open store")
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("accounts: begin migrations: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Multiple API/bot replicas may start at once. A transaction-scoped lock
	// serializes DDL and account backfill without leaving durable lock state.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('fetchmoona.accounts.schema.v1'))`); err != nil {
		return fmt.Errorf("accounts: acquire migration lock: %w", err)
	}

	var consoleUsersExists bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('public.console_users') IS NOT NULL`).Scan(&consoleUsersExists); err != nil {
		return fmt.Errorf("accounts: check console_users migration: %w", err)
	}
	if !consoleUsersExists {
		return ErrConsoleUsersMissing
	}
	var uuidGeneratorExists bool
	if err := tx.QueryRow(ctx, `SELECT to_regprocedure('gen_random_uuid()') IS NOT NULL`).Scan(&uuidGeneratorExists); err != nil {
		return fmt.Errorf("accounts: check UUID generator: %w", err)
	}
	if !uuidGeneratorExists {
		return ErrUUIDGeneratorMissing
	}
	if _, err := tx.Exec(ctx, migrationSQL, pgx.QueryExecModeSimpleProtocol); err != nil {
		return fmt.Errorf("accounts: apply migrations: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO accounts (console_user_id, plan, daily_quota_limit)
		SELECT users.id, policy.plan, policy.daily_quota_limit
		FROM console_users users
		CROSS JOIN account_entitlement_policies policy
		WHERE policy.plan = 'free'
		ON CONFLICT (console_user_id) DO NOTHING`); err != nil {
		return fmt.Errorf("accounts: backfill Console users: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("accounts: commit migrations: %w", err)
	}
	return nil
}

// Migrate is an alias for RunMigrations for startup wiring.
func (s *Store) Migrate(ctx context.Context) error {
	return s.RunMigrations(ctx)
}
