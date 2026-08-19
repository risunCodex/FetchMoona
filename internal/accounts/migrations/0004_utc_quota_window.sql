-- ── Migrate user_usage / guest_usage from rolling six-hour windows to
-- explicit UTC calendar days resetting at 00:00 UTC.
--
-- The previous schema stored a TIMESTAMPTZ `window_start` and reset whenever
-- `window_start + INTERVAL '6 hours'` was reached. That contradicted every
-- user-visible surface ("daily allowance resets at 00:00 UTC") and made the
-- quota window depend on the first request, not the calendar day.
--
-- This migration:
--   1. Adds a fresh `usage_date DATE` column that names the UTC day the row
--      belongs to. It is nullable for legacy rows so the deterministic
--      reset below can backfill safely without overcharging users.
--   2. Backfills `usage_date` from `(window_start AT TIME ZONE 'UTC')::date`
--      for existing rows. Existing six-hour counters are reset to zero so the
--      reset boundary matches the new calendar-day semantics; a user can be
--      granted extra allowance once but can never be overcharged.
--   3. Replaces `window_start` with a generated column bound to `usage_date`
--      so legacy readers still see a midnight-UTC timestamp and the rest of
--      the codebase keeps a single source of truth.
--   4. Adds supporting indexes for the new lookup shape.
--
-- The migration is idempotent for fresh schemas because every operation uses
-- `IF NOT EXISTS` or a guard check, and the deterministic zero reset cannot
-- overcharge users: the previous six-hour counter was at most `limit` minus
-- one accepted charge, and zero is always <= that value.

ALTER TABLE user_usage
    ADD COLUMN IF NOT EXISTS usage_date DATE;

UPDATE user_usage
   SET usage_date = ((window_start AT TIME ZONE 'UTC')::date)
 WHERE usage_date IS NULL;

-- Deterministic one-time reset: zero existing six-hour counters so the new
-- calendar-day semantics start from a clean baseline. Cannot overcharge.
UPDATE user_usage
   SET web_used = 0,
       telegram_used = 0,
       api_used = 0
 WHERE usage_date IS NOT NULL;

ALTER TABLE user_usage
    ALTER COLUMN usage_date SET NOT NULL;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
         WHERE table_schema = current_schema()
           AND table_name = 'user_usage'
           AND column_name = 'window_start'
           AND is_generated = 'NEVER'
    ) THEN
        ALTER TABLE user_usage DROP COLUMN window_start;
    END IF;
END$$;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.columns
         WHERE table_schema = current_schema()
           AND table_name = 'user_usage'
           AND column_name = 'window_start'
    ) THEN
        ALTER TABLE user_usage
            ADD COLUMN window_start TIMESTAMPTZ
                GENERATED ALWAYS AS (((usage_date + INTERVAL '1 day')::timestamp AT TIME ZONE 'UTC')) STORED;
    END IF;
END$$;

ALTER TABLE guest_usage
    ADD COLUMN IF NOT EXISTS usage_date DATE;

UPDATE guest_usage
   SET usage_date = ((window_start AT TIME ZONE 'UTC')::date)
 WHERE usage_date IS NULL;

UPDATE guest_usage
   SET used = 0
 WHERE usage_date IS NOT NULL;

ALTER TABLE guest_usage
    ALTER COLUMN usage_date SET NOT NULL;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
         WHERE table_schema = current_schema()
           AND table_name = 'guest_usage'
           AND column_name = 'window_start'
           AND is_generated = 'NEVER'
    ) THEN
        ALTER TABLE guest_usage DROP COLUMN window_start;
    END IF;
END$$;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.columns
         WHERE table_schema = current_schema()
           AND table_name = 'guest_usage'
           AND column_name = 'window_start'
    ) THEN
        ALTER TABLE guest_usage
            ADD COLUMN window_start TIMESTAMPTZ
                GENERATED ALWAYS AS (((usage_date + INTERVAL '1 day')::timestamp AT TIME ZONE 'UTC')) STORED;
    END IF;
END$$;

CREATE INDEX IF NOT EXISTS user_usage_date_idx ON user_usage (usage_date);
CREATE INDEX IF NOT EXISTS guest_usage_date_idx ON guest_usage (usage_date);