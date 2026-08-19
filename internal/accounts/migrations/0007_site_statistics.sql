-- Site statistics v2: every request tracked, atomic, spike-safe.
-- Replaces 0007 with a richer schema that records ALL ingress:
-- API, Telegram, browser, curl, Python, bots, even failures.

DROP TABLE IF EXISTS site_statistics CASCADE;

CREATE TABLE site_statistics (
    id              BIGSERIAL PRIMARY KEY,
    event_type      TEXT NOT NULL CHECK (event_type IN ('visitor', 'extraction', 'download', 'request')),
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT now(),

    -- Privacy-safe client fingerprint (no raw IP or UA stored)
    ip_prefix       TEXT NOT NULL DEFAULT '',
    user_agent_hash TEXT NOT NULL DEFAULT '',
    client_type     TEXT NOT NULL DEFAULT 'unknown',
    tls_version     TEXT NOT NULL DEFAULT '',
    http_version    TEXT NOT NULL DEFAULT '',

    -- Request context
    method          TEXT NOT NULL DEFAULT '',
    route           TEXT NOT NULL DEFAULT '',
    status_code     INT NOT NULL DEFAULT 0,
    platform        TEXT NOT NULL DEFAULT '',
    error_code      TEXT NOT NULL DEFAULT '',
    error_reason    TEXT NOT NULL DEFAULT '',
    response_ms     INT NOT NULL DEFAULT 0,

    -- Channel attribution
    channel         TEXT NOT NULL DEFAULT 'web'  -- web | api | telegram
);

-- Fast aggregation: today/total by event_type
CREATE INDEX IF NOT EXISTS idx_stats_type_date
    ON site_statistics (event_type, occurred_at DESC);

-- Fast client_type breakdown
CREATE INDEX IF NOT EXISTS idx_stats_client_type
    ON site_statistics (client_type, occurred_at DESC);

-- Fast error analysis
CREATE INDEX IF NOT EXISTS idx_stats_errors
    ON site_statistics (event_type, status_code, occurred_at DESC)
    WHERE status_code >= 400;

-- Fast channel breakdown
CREATE INDEX IF NOT EXISTS idx_stats_channel
    ON site_statistics (channel, occurred_at DESC);

-- Visitor dedup: one visitor per IP prefix per UTC day
CREATE UNIQUE INDEX IF NOT EXISTS idx_stats_visitor_dedup
    ON site_statistics (event_type, ip_prefix, CAST(occurred_at AT TIME ZONE 'UTC' AS date))
    WHERE event_type = 'visitor';

-- Retention: rows older than 30 days auto-cleaned by maintenance loop
CREATE INDEX IF NOT EXISTS idx_stats_retention
    ON site_statistics (occurred_at);

-- Aggregated daily rollup for fast homepage queries (avoids COUNT(*) on hot path)
CREATE TABLE IF NOT EXISTS site_stats_daily (
    day             DATE NOT NULL,
    event_type      TEXT NOT NULL,
    client_type     TEXT NOT NULL DEFAULT '',
    channel         TEXT NOT NULL DEFAULT '',
    count           INT NOT NULL DEFAULT 0,
    error_count     INT NOT NULL DEFAULT 0,
    PRIMARY KEY (day, event_type, client_type, channel)
);
