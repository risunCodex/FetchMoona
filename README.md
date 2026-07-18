# FetchMoona-go v4

Media extraction and download backend for [DownAria](https://downaria.vercel.app).
Paste a social media URL, get back downloadable media with metadata.

## Requirements

- Go 1.24+
- ffmpeg (optional — required for merge/convert and YouTube auto-merge)
- yt-dlp (optional — enables universal extraction for non-native platforms)
- curl_cffi 0.10.x–0.14.x (optional — enables yt-dlp browser impersonation for sites like Dailymotion)

## Setup

### Windows (PowerShell)

```powershell
# Clone and enter
cd FetchMoona-go

# Copy env config (optional — runs fine without it)
Copy-Item .env.example .env

# Port 8080 may be blocked on some Windows machines. Override:
$env:PORT="9090"

# Run
go run ./cmd/fetchmoona

# Build binary
go build -o fetchmoona.exe ./cmd/fetchmoona
.\fetchmoona.exe
```

PowerShell 5.1 Unicode fix (for CJK/emoji filenames in terminal output):
```powershell
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8
```

### Linux / macOS

```bash
cd FetchMoona-go

# Copy env config (optional)
cp .env.example .env

# Run
go run ./cmd/fetchmoona

# Build binary
go build -o fetchmoona ./cmd/fetchmoona
./fetchmoona
```

### ffmpeg (for merge/convert)

```bash
# Ubuntu/Debian
sudo apt install ffmpeg

# macOS
brew install ffmpeg

# Windows — download from https://ffmpeg.org/download.html, add to PATH
# Or via scoop:
scoop install ffmpeg
```

If ffmpeg is not in PATH, merge/convert endpoints return `503 Service Unavailable`.

### yt-dlp (universal extraction)

yt-dlp handles any platform not covered by native extractors (YouTube, Reddit,
SoundCloud, Vimeo, Dailymotion, and 1000+ more).

```bash
# pip (recommended — same Python env)
pip install yt-dlp

# Some sites (Dailymotion, etc.) require browser impersonation via curl_cffi.
# yt-dlp only supports curl_cffi 0.10.x–0.14.x — pin the version:
pip install "curl_cffi>=0.10,<0.15"
```

Verify impersonation is active:
```bash
yt-dlp --list-impersonate-targets   # should list Chrome/Safari targets
```

If yt-dlp is not in PATH, only the 7 native platforms are supported.
Override its location with `YTDLP_PATH`.

## Environment Variables

### Secret responsibility map

Keep every secret server-side and use **distinct random values per environment**. Do not put any value below in browser runtime config, source code, screenshots, or client requests.

| Variable | Owner / purpose | Rotation effect |
|---|---|---|
| `HMAC_SECRET` | Nuxt → Go HMAC V2 authentication. Must exactly match Nuxt `FETCHMOONA_HMAC_SECRET`. | Rotate both values together; mismatches fail closed for internal web/operator ingress. |
| `ACCOUNT_TELEMETRY_PEPPER` | Irreversible telemetry/risk subject hashes for canonical accounts. | Historical hashes no longer correlate across the rotation boundary; do not rotate casually. |
| `TELEGRAM_BOT_TOKEN` | Telegram Bot API identity. | Rotate in BotFather, then restart the unified `fetchmoona` server. Never reuse archived tokens. |
| `TELEGRAM_WEBHOOK_SECRET` | Verifies Telegram webhook requests. | Update bot webhook configuration and restart the bot together. |
| `TELEGRAM_REDIS_URL` | Shared callback/guest-quota Redis connection for production bot replicas. Requires a Redis-protocol `redis://` or TLS `rediss://` endpoint. | Replace when credentials rotate; bot fails closed if Redis is unavailable. |
| `TELEGRAM_ADMIN_IDS` | Comma-separated stable numeric Telegram user IDs allowed to use `/admin` and bypass Telegram quota. | Remove an ID and restart to revoke access; usernames and chat text are never trusted. |
| `INTERNAL_API_KEY` | Optional remote access credential for protected cookie endpoints. | Existing remote callers lose access until updated. |
| `DATABASE_URL` | PostgreSQL credentials for canonical account data. | Update both Nuxt and Go deployment configuration if they share the same database. |

The unified server requires the canonical account platform: set `ACCOUNTS_ENABLED=true`, `DATABASE_URL`, and `ACCOUNT_TELEMETRY_PEPPER`. Production additionally requires HMAC and shared Redis configuration; Telegram requires its token/webhook/Redis values when enabled.

| Variable | Default | Description |
|----------|---------|-------------|
| `HOST` | `127.0.0.1` | Bind address (loopback only) |
| `PORT` | `8080` | Listen port |
| `LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `LOG_FORMAT` | `pretty` | `pretty` (colored) / `json` (structured) |
| `EXTRACT_TIMEOUT` | `60s` | Max time per extraction |
| `DOWNLOAD_STALE_TIMEOUT` | `100s` | Abort download if idle (no bytes) this long |
| `DOWNLOAD_CONCURRENCY` | `8` | Initial parallel chunks per download (escalates to 12) |
| `MAX_CONCURRENT_DOWNLOADS` | `6` | Server-wide max active downloads (tune to bandwidth) |
| `MAX_FILE_SIZE_MB` | `892` | Max size of a single downloaded file (`0` = unlimited, max 10240) |
| `DOWNLOAD_DIR` | `<temp>/fetchmoona` | Base directory for downloads |
| `RATE_LIMIT_RPM` | `60` | Per-IP requests/min (`0` = disabled, max 1000) |
| `BODY_SIZE_LIMIT_MB` | `10` | Max request body size (max 100) |
| `SHUTDOWN_TIMEOUT` | `15s` | Graceful drain on SIGINT/SIGTERM |
| `TASK_TTL` | `30m` | How long finished tasks stay queryable |
| `MAX_TRACKED_TASKS` | `100` | Task records in memory before eviction (10–10000) |
| `TWITTER_BEARER_TOKEN` | (built-in) | Override Twitter API bearer token |
| `YTDLP_PATH` | (PATH lookup) | Override yt-dlp binary location |
| `INTERNAL_API_KEY` | (none) | Bearer credential for `/v1/cookies` endpoints. If unset, loopback-only access. |
| `HMAC_SECRET` | _(required)_ | Server-only HMAC-SHA256 signing secret for Nuxt `/v1/web/*` and `/v1/internal/operator/*` requests. Must match frontend. |
| `ALLOWED_ORIGIN` | (empty) | Strict CORS origin. Empty = wildcard `*` (dev). |
| `HMAC_MAX_AGE` | `5m` | Max age for HMAC request timestamps (anti-replay window). |
| `ACCOUNTS_ENABLED` | `false` | Enables canonical PostgreSQL accounts and one global UTC daily quota. Fails closed if its required configuration is unavailable. |
| `DATABASE_URL` | (empty) | Same PostgreSQL database used by Nuxt `console_users`; required when accounts are enabled. |
| `ACCOUNT_TELEMETRY_PEPPER` | (empty) | Private pepper for irreversible User-Agent clustering hash; required when accounts are enabled. |
| `account_entitlement_policies` (PostgreSQL) | `free=25` bootstrap policy | Canonical initial entitlement for new/backfilled Console accounts; modify through a reviewed database policy change, not an environment variable. |
| `TELEGRAM_BOT_TOKEN` | (empty) | Rotated BotFather token for the integrated Telegram runtime. |
| `APP_ENV` | (empty) | Explicit `development` (polling) or `production` (webhook) Telegram mode. |
| `TELEGRAM_WEBHOOK_URL` | (empty) | Required absolute HTTPS Telegram webhook endpoint in production (e.g., `https://api.downaria.web.id/webhook/telegram`). |
| `TELEGRAM_WEBHOOK_SECRET` | (empty) | Required 32–256 character URL-safe webhook secret in production. |
| `TELEGRAM_REDIS_URL` | (empty) | Required shared Redis URL in production for one-time callbacks and guest quota. Accepts Redis OSS/redis.io, Redis Cloud, Upstash TCP, and compatible managed Redis through `redis://` or `rediss://`. An Upstash REST `https://` URL is not compatible with this TCP Redis client. |
| `TELEGRAM_ADMIN_IDS` | (empty) | Comma-separated stable numeric Telegram user IDs. Listed IDs receive a scoped `/admin` command and bypass only Telegram quota charging; no username-based elevation exists. |

## Supported Platforms

### Native (full Chrome TLS fingerprint)

| Platform | Auth Required | Notes |
|----------|--------------|-------|
| Twitter/X | No | Guest token auto-managed |
| Facebook | Cookie (for stories/sensitive) | Public posts work without auth |
| Instagram | Cookie (for private/restricted) | Public posts work without auth |
| TikTok | No | Via tikwm.com API |
| Threads | No | Multi-profile HTML fetch |
| Pixiv | No | All content including R-18 |
| Pinterest | No | Images + video |

### Universal (via yt-dlp)

Any other URL falls through to yt-dlp — YouTube, Reddit, SoundCloud, Vimeo,
Dailymotion, Twitch, and 1000+ more. YouTube high-quality (1080p+) auto-merges
video+audio with ffmpeg. Responses are identical to native (`extract_profile`
differentiates: `risuncode.native` vs `external.dlp`).

## Cookie Setup (Instagram / Facebook)

For auth-gated content, add cookies via the API. Internal endpoints are
restricted to loopback access by default. Set `INTERNAL_API_KEY` to allow
remote access with `Authorization: Bearer <key>`.

```bash
# Add (auto-detects format: JSON array, Netscape, or raw header)
curl -X POST http://127.0.0.1:8080/v1/cookies \
  -H 'Content-Type: application/json' \
  -d '{"domain":"instagram.com","cookies":"sessionid=...; csrftoken=..."}'

# With API key (if INTERNAL_API_KEY is set):
curl -X POST http://127.0.0.1:8080/v1/cookies \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer your-secret-key' \
  -d '{"domain":"instagram.com","cookies":"sessionid=...; csrftoken=..."}'

# List (values hidden)
curl http://127.0.0.1:8080/v1/cookies

# Remove
curl -X DELETE http://127.0.0.1:8080/v1/cookies/<id>
```

Get cookies from browser DevTools → Application → Cookies:
- **Instagram**: `sessionid` + `csrftoken`
- **Facebook**: `c_user` + `xs`

## API Endpoints

### Programmatic media (API key)

External clients call these routes with a Console-issued `X-User-API-Key`.
Free plans cannot create keys; premium and max can. Without a key, requests may
be accepted as guest under a tight IP quota.

| Method | Path | Purpose | Auth |
|--------|------|---------|------|
| `POST` | `/v1/extract` | Extract media metadata | Optional `X-User-API-Key` |
| `POST` | `/v1/download` | Start download task | Optional `X-User-API-Key` |
| `GET` | `/v1/download/{id}` | Download status | Optional `X-User-API-Key` |
| `DELETE` | `/v1/download/{id}` | Cancel download | Optional `X-User-API-Key` |
| `GET` | `/v1/download/{id}/file` | Fetch completed file | Optional `X-User-API-Key` |
| `POST` | `/v1/merge` | Merge video+audio | Optional `X-User-API-Key` |
| `POST` | `/v1/convert` | Convert media format | Optional `X-User-API-Key` |
| `GET` | `/health` | Status, version, memory, uptime | None |
| `GET` | `/v1/openapi.json` | Mounted route contract | None |

### Browser HMAC media

The website uses Nuxt same-origin `/api/web/*` routes. Nuxt validates the
browser session, then signs private Go `/v1/web/*` media routes with HMAC V2.

### Server-managed endpoints

| Method | Path | Purpose | Auth |
|--------|------|---------|------|
| `POST` | `/v1/cookies` | Add cookie account | Loopback or `INTERNAL_API_KEY` |
| `GET` | `/v1/cookies` | List cookie accounts | Loopback or `INTERNAL_API_KEY` |
| `DELETE` | `/v1/cookies/{id}` | Remove cookie account | Loopback or `INTERNAL_API_KEY` |

## Authentication

The runtime has three distinct trust boundaries:

### Server-to-server HMAC signing

Nuxt signs its private `/v1/web/*` and `/v1/internal/operator/*` upstream calls with `HMAC_SECRET`. HMAC V2 binds the canonical method, path, query, timestamp, nonce, raw-body hash, trusted web channel, account ID, and (for operator routes) operator role. A valid signature is required before the backend consumes the nonce. This secret never reaches browser or programmatic clients.

### Programmatic API keys

Console issues per-user keys managed under `/v1/web/account/keys*`. Clients send `X-User-API-Key` on public media routes. Raw keys are returned only on create/rotate and stored only as hashes.

### Account and quota boundary

Accounts, quotas, Telegram linking, and media operations share one **6-hour rolling quota window** from first use (not UTC midnight). Usage channels are `web`, `api`, and `telegram` for attribution, and each channel carries its own counter.

#### Quota matrix

| State | Web | Telegram | Storage |
|---|---|---|---|
| Guest (anon web) | 12 | — | `guest_usage` (Postgres) |
| Telegram unlinked | — | 30 | Redis (`fetchmoona:telegram:guest-quota:<id>`, 6h TTL) |
| Free | 30 | 50 (if linked) | `user_usage` (Postgres) |
| Premium | 1000 | 1000 | `user_usage` |
| Max | 5000 | 5000 | `user_usage` |

`user_usage` schema:

```sql
CREATE TABLE user_usage (
    user_id       UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    web_used      INTEGER NOT NULL DEFAULT 0 CHECK (web_used >= 0),
    telegram_used INTEGER NOT NULL DEFAULT 0 CHECK (telegram_used >= 0),
    api_used      INTEGER NOT NULL DEFAULT 0 CHECK (api_used >= 0),
    window_start  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

Channels are independent: a free user who burns all 30 web downloads still has the full Telegram quota (when linked) and vice versa. The window expires automatically when `window_start + 6h <= now()`; the UPSERT inside `consumeTx` resets the affected counter without an extra cron.

## Account platform and Telegram deployment

Enable the account platform only after Nuxt and FetchMoona use the **same** PostgreSQL database. Startup applies additive schema migrations to create the canonical users table and related structures. Account billing fails closed when its database or telemetry pepper is unavailable; it never silently downgrades account traffic to unlimited guest access.

Telegram is integrated into the main API server. When `TELEGRAM_BOT_TOKEN` is set:

- **Production (`APP_ENV=production`)**: Webhook registered at `TELEGRAM_WEBHOOK_URL` (e.g., `https://api.downaria.web.id/webhook/telegram`), verified with `TELEGRAM_WEBHOOK_SECRET`. Requires `TELEGRAM_REDIS_URL` for shared callback state and guest quota.
- **Development (`APP_ENV=development`)**: Long polling mode, no webhook. Uses in-memory callback/guest stores.

The Telegram webhook handler is mounted on `/webhook/telegram` on the primary API server (port 8080). It has its own trust boundary with secret-token validation and body limits, independent of HMAC/CORS/general browser rate limiting. The bot calls the shared Go extraction/download core directly; it never calls FetchMoona's public HTTP API or exposes source/CDN URLs, task paths, keys, cookies, HMAC data, or raw telemetry secrets.

The Telegram runtime is built on [`gopkg.in/telebot.v4`](https://gopkg.in/telebot.v4) v4.0.0-beta.10. The `Client` struct wraps `*telebot.Bot`, replacing the prior hand-rolled multipart/raw-HTTP path. Update types (`Update`, `Message`, `CallbackQuery`, `Chat`, `User`) live alongside the library types but never leak to the dispatcher.

**Menu auto-sync on deploy**: `Runtime.SyncCommandMenu(ctx)` is called from `server.go` `newTelegram` after the runtime is built. Each startup re-pushes the command menu in the default scope plus `id` and `en` locales, so deploys always refresh the bot menu without manual intervention. A `setMyCommands` failure must never block the webhook.

**Media presentation**:
- Captions drop the author/profile line by design. Instagram captions wrap in `<expandable_blockquote>` so long text collapses by default instead of pushing the inline keyboard off-screen.
- Inline keyboard after media delivery uses a 1 / 2-3 grid:
  - **Row 1**: `🎧 Convert to MP3` (callback, server-side ffmpeg convert)
  - **Row 2**: alternative-quality URL button (`𝗛𝗗` or `𝗦𝗗`) side-by-side with `Origin URL`
- Quota-exceeded reply embeds a human-readable countdown to the next reset window (`3h 45m`).
- Bot copy is bilingual (`id` + `en`); friendly multi-line for status/error/help; single-line for progress. See [`docs/bot-breakdown.md`](docs/bot-breakdown.md) for the full message matrix and ASCII layouts.

## Development

```bash
go test ./...     # 22 packages
go vet ./...      # static analysis
gofmt -l .        # formatting check
```

See [AGENTS.md](AGENTS.md) for architecture and coding conventions.
