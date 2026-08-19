-- Durable Telegram webhook update reservations.
--
-- Each row represents one Telegram update that has been admitted into the
-- webhook ingress. The primary key is the Telegram-provided `update_id`,
-- which is globally unique per bot and monotonically increases across
-- retries, so it naturally deduplicates Telegram's own retry behavior.
--
-- A stable `operation_id` is generated on the first admission. Every
-- downstream extract, quota, download, and delivery call for that update
-- carries the same `operation_id`, so a Telegram retry after a crash can
-- resume work without re-billing or re-uploading.
--
-- The lease model has two timeouts:
--   - `lease_expires_at` bounds how long the active worker may hold the
--     reservation. A new worker can reclaim the reservation only after
--     this time has passed.
--   - `expires_at` bounds the overall record lifetime so a never-completed
--     update cannot occupy the table indefinitely.
--
-- State is a finite set: `processing` while a worker holds the lease,
-- `completed` after a successful dispatch and outcome persistence, or
-- `failed` when the worker marks the dispatch unrecoverable for this
-- update. Telegram retries after `completed` or `failed` return success
-- without dispatching again; after `processing` they return success only
-- if the lease has expired (so a crashed worker cannot double-charge).
CREATE TABLE telegram_update_reservations (
    -- Telegram-supplied monotonic update identifier. PRIMARY KEY enforces
    -- at most one reservation per update_id across replicas.
    update_id        BIGINT PRIMARY KEY,
    -- Stable per-update identifier generated on first admission. Reused
    -- across reservation, dispatch, quota, download, and delivery so
    -- retries after crashes continue the same operation.
    operation_id     UUID NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    -- Bounded lifecycle states. CHECK keeps the column honest even if a
    -- future migration typo forgets to update application code.
    state            TEXT NOT NULL DEFAULT 'processing'
        CHECK (state IN ('processing', 'completed', 'failed')),
    -- Owner instance lets future extensions detect a cross-replica
    -- handover; reservation logic only consults the lease/expire times.
    owner_instance   TEXT NOT NULL DEFAULT '',
    -- Last admitted payload class for safe observability. Telegram update
    -- bodies themselves never enter this table.
    update_kind      TEXT NOT NULL DEFAULT 'unknown'
        CHECK (update_kind IN ('message', 'callback_query', 'unknown')),
    -- Bounded processing lease. A crashed worker forfeits its lease once
    -- `now()` exceeds this timestamp.
    lease_expires_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- Hard expiration for the whole reservation so abandoned updates
    -- eventually age out of the table.
    expires_at       TIMESTAMPTZ NOT NULL,
    -- Optional terminal outcome message safe for logs and metrics.
    outcome_code     TEXT,
    -- Bookkeeping timestamps.
    admitted_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at     TIMESTAMPTZ,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Supports bounded retention sweeps on the hard expiration column.
CREATE INDEX telegram_update_reservations_expiry_idx
    ON telegram_update_reservations (expires_at);

-- Partial index over active leases so the reclaim sweep can target only
-- the rows that could still be reclaimable. Completed/failed rows are
-- excluded because they are no longer eligible for reclaim.
CREATE INDEX telegram_update_reservations_processing_lease_idx
    ON telegram_update_reservations (lease_expires_at)
    WHERE state = 'processing';
