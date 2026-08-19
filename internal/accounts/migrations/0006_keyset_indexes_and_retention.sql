-- Keyset pagination indexes matching deterministic sort and hot filter patterns.
CREATE INDEX IF NOT EXISTS idx_usage_events_keyset
    ON usage_events (user_id, occurred_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_usage_events_channel_keyset
    ON usage_events (user_id, channel, occurred_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_users_keyset
    ON users (created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_users_plan_keyset
    ON users (plan, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_users_status_keyset
    ON users (status, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_audit_events_keyset
    ON audit_events (target_user_id, occurred_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_runtime_tasks_status_keyset
    ON runtime_tasks (status, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_runtime_events_keyset
    ON runtime_events (occurred_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_telegram_updates_expiry
    ON telegram_update_reservations (expires_at);

CREATE INDEX IF NOT EXISTS idx_guest_daily_usage_date
    ON guest_daily_usage (usage_date);
