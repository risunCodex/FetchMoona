# Fetchmoona Integration Test Scenarios

Manual test playbook for validating failover, buffering, and orphan-detection behavior.
Run these after any change to `ConfigService`, `HybridStatsStore`, `HybridRateLimiter`, or job lifecycle code.

---

## 1. Redis Failover Test

**Goal:** Verify `HybridRateLimiter` falls back to in-memory rate limiting when Redis is unavailable, then recovers automatically.

**Prerequisites:**
- Redis running locally (e.g. `redis-server` on `localhost:6379`)
- `BOT_REDIS_URL=redis://localhost:6379` set in `.env.local`
- Server running: `go run ./cmd/fetchmoona`

**Steps:**

```bash
# 1. Confirm Redis is healthy and rate limiter is using it
curl -s http://localhost:8080/health | jq .

# 2. Send several requests to a rate-limited route to confirm Redis-backed limiting works
for i in $(seq 1 5); do
  curl -s -o /dev/null -w "%{http_code}\n" http://localhost:8080/api/v1/extract \
    -H "Content-Type: application/json" \
    -d '{"url":"https://example.com"}'
done

# 3. Kill Redis
redis-cli shutdown nosave   # or: kill $(pgrep redis-server)

# 4. Immediately send more requests — should still work (in-memory fallback)
for i in $(seq 1 5); do
  curl -s -o /dev/null -w "%{http_code}\n" http://localhost:8080/api/v1/extract \
    -H "Content-Type: application/json" \
    -d '{"url":"https://example.com"}'
done

# 5. Check server logs for degraded warning
# Expected log: level=WARN msg="Rate limiter degraded to in-memory mode"

# 6. Restart Redis
redis-server --daemonize yes

# 7. Wait ~30 seconds (3 × 10s health-check ticks with 3 consecutive successes required)
sleep 35

# 8. Check server logs for recovery
# Expected log: level=INFO msg="Rate limiter recovered to Redis mode"
```

**Expected outcomes:**
- Steps 2 and 4 both return HTTP responses (not 500s)
- Step 5 log shows `degraded to in-memory mode`
- Step 8 log shows `recovered to Redis mode`
- No requests are dropped during the transition

**What to check in code:** `internal/api/middleware/ratelimit_redis.go`
- `markDegraded()` is called on first Redis error
- `healthCheck()` requires 3 consecutive successes before `clearDegraded()`
- `AllowWithRetry()` routes to `h.fallback` when `isDegraded()` is true

---

## 2. DB Config Failover Test

**Goal:** Verify that when `DATABASE_URL` is set but the DB is unreachable, the service starts and serves media routes using env-var defaults, and DB-backed features (API key enforcement, rate-limit rules, usage recording) fail open gracefully.

**Prerequisites:**
- `DATABASE_URL` set to a valid but currently unreachable DSN (e.g. wrong port)
- `WEB_SHARED_SECRET` set to a 32+ char value

**Steps:**

```bash
# 1. Set DATABASE_URL to an unreachable endpoint
export DATABASE_URL="postgresql://user:pass@localhost:9999/db"

# 2. Start the server — it should start successfully
go run ./cmd/fetchmoona &
SERVER_PID=$!

# 3. Confirm server is up
curl -s http://localhost:8080/healthz/live

# 4. Confirm media extraction works without DB
curl -s http://localhost:8080/api/v1/extract \
  -H "Content-Type: application/json" \
  -d '{"url":"https://www.youtube.com/watch?v=dQw4w9WgXcQ"}'

# 5. Confirm API key enforcement is NOT active (fails open)
# Should return 200 or 400 (not 401)
curl -s -o /dev/null -w "%{http_code}\n" http://localhost:8080/api/v1/extract \
  -H "Content-Type: application/json" \
  -d '{"url":"https://example.com"}'

# 6. Restore DATABASE_URL to a working DSN and restart
kill $SERVER_PID
export DATABASE_URL="postgresql://..."
go run ./cmd/fetchmoona &

# 7. Confirm DB-backed features now activate
curl -s http://localhost:8080/health | jq .
```

**Expected outcomes:**
- Step 2: Server starts without fatal error (usage service falls back to `nullService`)
- Step 3: `/healthz/live` returns `{"status":"ok"}`
- Step 4: Extract route works normally
- Step 5: No 401 (API key not required when DB unavailable)
- After step 6: DB-backed features activate on next request

**What to check in code:** `internal/usage/service.go`
- `NewService()` returns `&nullService{}` when DSN is empty or schema check fails with `ErrCoreSchemaUnavailable`
- `nullService.APIKeyRequired()` always returns `false`
- `nullService.RecordUsage()` is a no-op
- `nullService.RateLimitRules()` returns `nil, nil`

**Config cache TTLs to verify:**
- `apiKeyRequired` cached for 30 seconds (`apiKeyRequiredExpiresAt = now.Add(30 * time.Second)`)
- `rateLimitRules` cached for 15 seconds (`rateLimitRulesExpiresAt = now.Add(15 * time.Second)`)
- User/API-key role cached for 30 seconds

---

## 3. Stats Buffering Test

**Goal:** Verify that usage events are recorded to the DB when available, and that the service continues operating (silently dropping stats) when the DB is temporarily unavailable.

**Prerequisites:**
- Working `DATABASE_URL` with core schema applied
- Server running with DB connected

**Steps:**

```bash
# 1. Confirm DB is connected and stats are recording
curl -s http://localhost:8080/api/v1/extract \
  -H "Content-Type: application/json" \
  -d '{"url":"https://example.com"}'

# Check DB for the event
psql $DATABASE_URL -c "SELECT count(*) FROM public.events ORDER BY created_at DESC LIMIT 5;"

# 2. Simulate DB disconnect by blocking the DB port (or stopping Postgres)
# On Linux: sudo iptables -A OUTPUT -p tcp --dport 5432 -j DROP
# On macOS: sudo pfctl -e && echo "block out proto tcp to any port 5432" | sudo pfctl -f -
# On Windows: netsh advfirewall firewall add rule name="BlockPG" protocol=TCP dir=out remoteport=5432 action=block

# 3. Make several requests while DB is blocked
for i in $(seq 1 10); do
  curl -s -o /dev/null -w "%{http_code}\n" http://localhost:8080/api/v1/extract \
    -H "Content-Type: application/json" \
    -d '{"url":"https://example.com"}'
done

# 4. Confirm requests still succeed (not 500)
# Expected: all return 200 or 400 (not 500)

# 5. Check server logs — should see DB errors logged but not fatal
# Expected: errors logged for RecordUsage failures, service continues

# 6. Restore DB connectivity
# On Linux: sudo iptables -D OUTPUT -p tcp --dport 5432 -j DROP
# On macOS: sudo pfctl -f /etc/pf.conf
# On Windows: netsh advfirewall firewall delete rule name="BlockPG"

# 7. Make a new request — DB recording should resume
curl -s http://localhost:8080/api/v1/extract \
  -H "Content-Type: application/json" \
  -d '{"url":"https://example.com"}'

psql $DATABASE_URL -c "SELECT created_at, action FROM public.events ORDER BY created_at DESC LIMIT 3;"
```

**Expected outcomes:**
- Steps 3–4: All requests return non-500 responses
- Step 5: DB errors are logged but do not crash the server
- Step 7: New events appear in DB after reconnect

**Important note:** Events during the DB outage are **not buffered** — they are silently dropped. This is by design (fire-and-forget analytics). The test confirms the service degrades gracefully, not that events are replayed.

**What to check in code:** `internal/usage/service.go`
- `RecordUsage()` calls `WriteEvent()` and the `INSERT INTO daily_stats` — both return errors that callers log but do not propagate to HTTP responses
- `APIKeyRequired()` falls back to last-known cached value on DB error; if never loaded, defaults to `true` (safe default)
- `RateLimitRules()` falls back to last-known cached rules on DB error; if never loaded, returns error (no rules = allow all)

---

## 4. Job Orphan Detection Test

**Goal:** Verify that jobs left in `pending`/`downloading`/`merging` state after a server restart are detected and marked `failed` by the cleanup goroutine.

**Prerequisites:**
- Server running
- `JOB_DIR` accessible (default: OS temp + `/fetchmoona/jobs`)

**Steps:**

```bash
# 1. Start a long-running job (use a large video URL or a slow network)
JOB_RESPONSE=$(curl -s http://localhost:8080/api/v1/download \
  -H "Content-Type: application/json" \
  -d '{"url":"https://www.youtube.com/watch?v=dQw4w9WgXcQ","format":"mp4"}')

JOB_ID=$(echo $JOB_RESPONSE | jq -r '.job_id // .id')
echo "Job ID: $JOB_ID"

# 2. Confirm job is in an active state
curl -s http://localhost:8080/api/v1/jobs/$JOB_ID | jq .state

# 3. Kill the server abruptly (simulates crash/restart)
kill -9 $(pgrep -f "fetchmoona")

# 4. Inspect the job file on disk — state should still be "downloading" or "pending"
cat $(find /tmp/fetchmoona/jobs -name "${JOB_ID}.json" 2>/dev/null || \
      find $TEMP/fetchmoona/jobs -name "${JOB_ID}.json" 2>/dev/null) | jq .state

# 5. Restart the server
go run ./cmd/fetchmoona &

# 6. Wait for the cleanup goroutine to run (fires every 5 minutes)
# To test faster, temporarily reduce the ticker in NewJobManager to 10s
sleep 310  # or 15s if ticker was reduced

# 7. Check the job state — should now be "failed"
curl -s http://localhost:8080/api/v1/jobs/$JOB_ID | jq '{state, error}'
```

**Expected outcomes:**
- Step 4: Job file shows `"state": "downloading"` or `"pending"` (not yet cleaned up)
- Step 7: Job shows `"state": "failed"` with `"error": {"code": "job_timeout", "message": "job exceeded maximum duration"}`

**What to check in code:** `internal/storage/jobs.go`
- `NewJobManager()` starts a goroutine with a 5-minute ticker calling `cleanupStuckJobs(30 * time.Minute)`
- `cleanupStuckJobs()` checks `m.active` map — but after restart, `m.active` is empty (in-memory only)
- **Known limitation:** The current implementation only detects jobs that are in `m.active` at runtime. Jobs orphaned by a crash are NOT automatically detected on restart because `m.active` is not persisted to disk.

**Workaround for orphan detection after crash:**
The cleanup goroutine only catches jobs that exceed `maxDuration` while the server is running. For true crash-recovery orphan detection, a startup scan of the job directory would be needed. This is a known gap — see the README for the documented behavior.

**Alternative test (stuck job, no crash):**
```bash
# Start a job, wait for it to exceed JOB_TIMEOUT (default 30m)
# The cleanup goroutine will mark it failed after 30m + up to 5m cleanup interval
```

---

## Code Review Notes

### ConfigService (`internal/config/`)

| Check | Status | Notes |
|-------|--------|-------|
| Error handling on invalid env values | ✅ | `durationEnvOrDefault`, `intEnvOrDefault`, `bytesEnvOrDefault` all return typed errors |
| Fallback to defaults when env unset | ✅ | All helpers return `fallback` when env var is empty |
| Cache TTL validation | ✅ | `validate()` checks `Cache.TTL > 0` |
| `WEB_SHARED_SECRET` minimum length | ✅ | Validated at 32 chars minimum |
| `EXTRACT_TIMEOUT` upper bound | ✅ | Must be `< 5 minutes` |
| `MAX_MEDIA_DURATION` upper bound | ✅ | Must be `< 2 hours` |

**No issues found.** Config is loaded once at startup; API-key requirement and availability are loaded from `public.system_config`; broader runtime config still falls back to environment values unless DB config is explicitly enabled.

### HybridStatsStore (`internal/usage/service.go`)

| Check | Status | Notes |
|-------|--------|-------|
| Buffer logic | N/A | No explicit buffer — stats are written directly to DB; failures are logged and dropped |
| Flush mechanism | N/A | No flush queue; `RecordUsage` is synchronous fire-and-forget |
| Re-buffer on failure | N/A | Not implemented; events during DB outage are lost |
| Cache TTL for settings | ✅ | 30s for `apiKeyRequired`, 15s for `rateLimitRules`, 30s for user roles |
| Fallback on DB error | ✅ | Returns last-known cached value; safe defaults if never loaded |
| Goroutine leak prevention | ✅ | `cleanupExpiredRoles()` goroutine exits on `s.stop` channel close |
| `Close()` idempotency | ✅ | Uses `sync.Once` |

**Note:** The name "HybridStatsStore" from the task description maps to the `Service` struct in `usage/service.go`. There is no separate buffer/flush mechanism — the design is direct-write with graceful degradation.

### HybridRateLimiter (`internal/api/middleware/ratelimit_redis.go`)

| Check | Status | Notes |
|-------|--------|-------|
| Redis failover | ✅ | `markDegraded()` on first error, routes to in-memory fallback |
| Recovery | ✅ | `healthCheck()` requires 3 consecutive pings before `clearDegraded()` |
| Timeout on Redis ops | ✅ | 50ms context timeout on `allowRedis()` |
| In-memory fallback | ✅ | `h.fallback` is always initialized |
| Goroutine cleanup | ✅ | `Stop()` closes Redis client and stops fallback |

**Issue found:** `healthCheck()` goroutine has no stop channel — it runs until the process exits. This is acceptable for a long-lived service but means `Stop()` does not cleanly terminate the health-check goroutine. Low severity.

### Job Orphan Detection (`internal/storage/jobs.go`)

| Check | Status | Notes |
|-------|--------|-------|
| Cleanup goroutine | ✅ | Runs every 5 minutes via ticker |
| Stuck job threshold | ✅ | `cleanupStuckJobs(30 * time.Minute)` |
| Marks failed correctly | ✅ | Sets `StateFailed` + `JobError{Code: "job_timeout"}` |
| Goroutine exits on close | ✅ | Exits on `m.done` channel |
| Crash-recovery orphans | ⚠️ | `m.active` is in-memory only; jobs orphaned by crash are not detected on restart |
| Panic recovery | ✅ | `run()` has `recover()` that marks job failed |
| Context timeout | ✅ | Each job gets `context.WithTimeout(ctx, m.jobTimeout)` |

**Gap:** After a server crash, jobs with state `pending`/`downloading`/`merging` on disk are not automatically marked `failed` on restart. The `m.active` map is empty after restart, so `cleanupStuckJobs` has nothing to clean. A startup scan of the job directory would close this gap.
