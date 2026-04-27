# Fetchmoona Configuration

## Environment Variables

### Required

| Variable | Description | Example |
|----------|-------------|---------|
| `PORT` | HTTP server port | `8080` |
| `LOG_LEVEL` | Logging level | `info`, `debug`, `warn`, `error` |
| `LOG_FORMAT` | Log output format | `pretty`, `json` |
| `YTDLP_BINARY` | Path to yt-dlp binary | `yt-dlp` or `/usr/local/bin/yt-dlp` |
| `WEB_SHARED_SECRET` | HMAC secret for web trust | `change-this-shared-secret` |

### Authentication

| Variable | Description | Default |
|----------|-------------|---------|
| `WEB_SIGNATURE_MAX_AGE` | Max age for HMAC signatures | `60s` |
| `DATABASE_URL` | Supabase/PostgreSQL DSN for API keys, usage tracking, and Telegram bot state | - |

**Example Supabase Transaction Pooler DSN:**
```
postgresql://postgres.<project-ref>:<db-password>@aws-0-<region>.pooler.supabase.com:6543/postgres?sslmode=require
```

### Telegram Bot

| Variable | Description | Default |
|----------|-------------|---------|
| `TELEGRAM_BOT_TOKEN` | Bot token from BotFather | - |
| `TELEGRAM_ADMIN_IDS` | Comma-separated numeric admin Telegram IDs | - |
| `TELEGRAM_BOT_USERNAME` | Bot username for `/command@bot_username` matching | - |
| `TELEGRAM_ADMIN_USERNAME` | Optional comma-separated admin username fallback | - |
| `BOT_REDIS_URL` | Optional Redis protocol URL or `host:port` for bot rate limits | in-memory |
| `BOT_REDIS_PASSWORD` | Optional Redis password when not embedded in `BOT_REDIS_URL` | - |
| `FETCHMOONA_API_URL` | Bot API base URL | `http://localhost:8080/api/v1` |
| `FETCHMOONA_API_KEY` | Bot API key when API key enforcement is enabled | - |
| `BOT_MAX_FILE_SIZE_MB` | Bot file size cap | `500` |
| `BOT_DOWNLOAD_TIMEOUT` | Bot download timeout | `300s` |
| `BOT_SESSION_TTL` | Bot session TTL | `30m` |

The Telegram bot uses long polling only. `BOT_REDIS_URL` must be a Redis protocol endpoint (`redis://`, `rediss://`, or `host:port`), not an Upstash REST URL.

### HTTP Server Tuning

| Variable | Description | Default |
|----------|-------------|---------|
| `HTTP_READ_TIMEOUT` | Max time to read request | `15s` |
| `HTTP_WRITE_TIMEOUT` | Max time to write response | `5m` |
| `HTTP_IDLE_TIMEOUT` | Keep-alive timeout | `60s` |

### Extraction

| Variable | Description | Default |
|----------|-------------|---------|
| `EXTRACT_TIMEOUT` | Max time for metadata extraction | `45s` |
| `EXTRACT_CACHE_TTL` | Cache duration for extraction results | `10m` |
| `EXTRACT_CACHE_DIR` | Cache directory (empty = in-memory) | - |
| `YTDLP_CONCURRENT_FRAGMENTS` | Parallel fragment downloads | `16` |

### Storage Paths

| Variable | Description | Default |
|----------|-------------|---------|
| `FETCHMOONA_TEMP_DIR` | Temporary files root | OS temp + `/fetchmoona` |
| `FETCHMOONA_STATS_DIR` | Persistent stats directory | User local app data |
| `ARTIFACT_DIR` | Completed artifacts | `<temp>/artifacts` |
| `JOB_DIR` | Job state files | `<temp>/jobs` |

### Limits

| Variable | Description | Default |
|----------|-------------|---------|
| `MAX_DOWNLOAD_BYTES` | Max download size | `935329792` (892MB) |
| `MAX_OUTPUT_BYTES` | Max output file size | `935329792` (892MB) |
| `MAX_MEDIA_DURATION` | Max video duration | `119m` |
| `ARTIFACT_TTL` | Artifact expiration | `30m` |
| `ARTIFACT_MAX_BYTES` | Max artifact storage | `2147483648` (2GB) |
| `JOB_TIMEOUT` | Max job processing time | `30m` |
| `WORKSPACE_TTL` | Merge workspace expiration | `30m` |

### Rate Limiting

Fetchmoona route rate limits are DB-backed and loaded from `public.rate_limit_rules`.

Rule fields:

| Field | Description |
|-------|-------------|
| `route_pattern` | Route prefix match (e.g. `/api/v1/download`) |
| `role_name` | Optional role label used by limiter resolution |
| `max_requests` | Max requests allowed in window |
| `window_seconds` | Window duration in seconds |
| `active` | Whether rule is active |

Notes:
- Identity keying is `api_key_id` (API key caller), `user_id` (trusted web user), otherwise client IP.
- Rules are managed from DownAria admin panel (`/admin/rate-limits`).
- If no rule matches, requests are allowed.
- Fresh schema migrations seed baseline active rules only when `public.rate_limit_rules` is still empty.
- Current default role labels:
  - `public` (guest / anonymous)
  - `user` (logged-in free user)
  - `premium`
  - `premium_plus`
  - `admin` is treated as unlimited in middleware (skips limiter)

### Outbound Security

| Variable | Description | Default |
|----------|-------------|---------|
| `OUTBOUND_BLOCKED_CIDRS` | Comma-separated blocked IP ranges | - |
| `OUTBOUND_MAX_IDLE_CONNS` | Max idle connections | `128` |
| `OUTBOUND_MAX_IDLE_CONNS_PER_HOST` | Max idle per host | `32` |
| `OUTBOUND_MAX_CONNS_PER_HOST` | Max connections per host | `32` |
| `OUTBOUND_IDLE_CONN_TIMEOUT` | Idle connection timeout | `90s` |
| `OUTBOUND_RESPONSE_HEADER_TIMEOUT` | Response header timeout | `20s` |

**Example blocked CIDRs:**
```
OUTBOUND_BLOCKED_CIDRS=10.0.0.0/8,172.16.0.0/12,192.168.0.0/16
```

## Deployment Modes

### Standalone Mode (Recommended)

```bash
PORT=8080
LOG_LEVEL=info
YTDLP_BINARY=yt-dlp
WEB_SHARED_SECRET=your-secret-here
DATABASE_URL=postgresql://...
```

- Public API protected by API keys
- Web routes protected by HMAC from DownAria

### Development Mode

```bash
ENV=development
PORT=8080
LOG_LEVEL=debug
LOG_FORMAT=pretty
YTDLP_BINARY=yt-dlp
WEB_SHARED_SECRET=dev-secret
```

- No API key required
- Verbose logging
- Pretty-printed logs

## Database Schema

When `DATABASE_URL` is configured, Fetchmoona expects:

API key enforcement is controlled by the `system.settings` row:

```sql
INSERT INTO system.settings (key, value, category, is_sensitive)
VALUES ('fetchmoona.api_key_required', 'true'::jsonb, 'security', false)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now();
```

### Tables

**`accounts.api_keys`**
```sql
CREATE TABLE accounts.api_keys (
  id UUID PRIMARY KEY,
  user_id UUID,
  key_hash TEXT NOT NULL,
  is_active BOOLEAN DEFAULT true,
  last_used_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ DEFAULT now()
);
```

**`metrics.events`**
```sql
CREATE TABLE metrics.events (
  id BIGSERIAL PRIMARY KEY,
  event_type TEXT,
  platform TEXT,
  user_id TEXT,
  status TEXT,
  duration_ms BIGINT,
  file_size BIGINT,
  ip_hash TEXT,
  ua_hash TEXT,
  metadata JSONB,
  created_at TIMESTAMPTZ DEFAULT now()
);
```

**`metrics.daily_stats`**
```sql
CREATE TABLE metrics.daily_stats (
  date DATE NOT NULL,
  platform TEXT NOT NULL,
  access_type TEXT NOT NULL,
  extractions BIGINT DEFAULT 0,
  downloads BIGINT DEFAULT 0,
  errors BIGINT DEFAULT 0,
  bytes_total BIGINT DEFAULT 0,
  avg_duration_ms BIGINT DEFAULT 0,
  updated_at TIMESTAMPTZ DEFAULT now(),
  PRIMARY KEY (date, platform, access_type)
);
```

## Performance Tuning

### High Traffic

```bash
OUTBOUND_MAX_CONNS_PER_HOST=64
YTDLP_CONCURRENT_FRAGMENTS=32
```

### Low Memory

```bash
EXTRACT_CACHE_DIR=  # Disable cache
OUTBOUND_MAX_IDLE_CONNS=32
OUTBOUND_MAX_IDLE_CONNS_PER_HOST=8
```

### Large Files

```bash
MAX_DOWNLOAD_BYTES=5368709120  # 5GB
MAX_OUTPUT_BYTES=5368709120
HTTP_WRITE_TIMEOUT=30m
JOB_TIMEOUT=60m
```
