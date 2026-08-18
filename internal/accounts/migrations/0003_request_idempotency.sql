-- Request idempotency for persistent, replay-safe media task starts.
-- Raw idempotency keys, API keys, URLs, cookies, and request bodies are never
-- stored. Only a stable hash bound to principal + operation + request is kept,
-- plus the resulting task ID so a replay returns the original response.
CREATE TABLE request_idempotency (
    -- idempotency_hash is the 64-char hex SHA-256 of
    -- canonical(principal_fingerprint, operation, validated_request).
    idempotency_hash   CHAR(64) PRIMARY KEY,
    -- operation_class distinguishes download/merge/convert/telegram etc.
    operation_class    TEXT NOT NULL,
    principal_hash     CHAR(64) NOT NULL,
    request_hash       CHAR(64) NOT NULL,
    task_id            UUID,
    task_status        TEXT NOT NULL DEFAULT 'pending',
    owner_instance_id  TEXT NOT NULL DEFAULT '',
    response_json      TEXT,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    reserved_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at       TIMESTAMPTZ,
    expires_at         TIMESTAMPTZ NOT NULL,
    lease_expires_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_request_idempotency_expiry ON request_idempotency (expires_at);
CREATE INDEX idx_request_idempotency_pending ON request_idempotency (expires_at)
    WHERE task_status = 'pending';