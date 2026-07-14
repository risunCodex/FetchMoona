# FetchMoona-go v3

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
| `TELEGRAM_BOT_TOKEN` | Telegram Bot API identity. | Rotate in BotFather, then restart only `cmd/telegram-bot`. Never reuse archived tokens. |
| `TELEGRAM_WEBHOOK_SECRET` | Verifies Telegram webhook requests. | Update bot webhook configuration and restart the bot together. |
| `TELEGRAM_REDIS_URL` | Shared callback/guest-quota Redis connection for production bot replicas. | Replace when credentials rotate; bot fails closed if Redis is unavailable. |
| `INTERNAL_API_KEY` | Optional remote access credential for protected cookie endpoints. | Existing remote callers lose access until updated. |
| `DATABASE_URL` | PostgreSQL credentials for canonical account data. | Update both Nuxt and Go deployment configuration if they share the same database. |

All optional. Server runs with zero config except the relevant feature flags: account mode requires `DATABASE_URL` + `ACCOUNT_TELEMETRY_PEPPER`, and production Telegram requires its token/webhook/Redis configuration.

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
| `INTERNAL_API_KEY` | (none) | Bearer credential for `/api/v1/cookies` endpoints. If unset, loopback-only access. |
| `HMAC_SECRET` | _(required)_ | Server-only HMAC-SHA256 signing secret for Nuxt `/api/v1/web/*` and `/api/v1/internal/operator/*` requests. Must match frontend. |
| `ALLOWED_ORIGIN` | (empty) | Strict CORS origin. Empty = wildcard `*` (dev). |
| `HMAC_MAX_AGE` | `5m` | Max age for HMAC request timestamps (anti-replay window). |
| `ACCOUNTS_ENABLED` | `false` | Enables canonical PostgreSQL accounts and one global UTC daily quota. Fails closed if its required configuration is unavailable. |
| `DATABASE_URL` | (empty) | Same PostgreSQL database used by Nuxt `console_users`; required when accounts are enabled. |
| `ACCOUNT_TELEMETRY_PEPPER` | (empty) | Private pepper for irreversible User-Agent clustering hash; required when accounts are enabled. |
| `account_entitlement_policies` (PostgreSQL) | `free=25` bootstrap policy | Canonical initial entitlement for new/backfilled Console accounts; modify through a reviewed database policy change, not an environment variable. |
| `TELEGRAM_BOT_TOKEN` | (empty) | Rotated BotFather token for the dedicated `cmd/telegram-bot` process. |
| `APP_ENV` | (empty) | Explicit `development` (polling) or `production` (webhook) Telegram mode. |
| `TELEGRAM_WEBHOOK_URL` | (empty) | Required absolute HTTPS Telegram webhook endpoint in production. |
| `TELEGRAM_WEBHOOK_SECRET` | (empty) | Required 32–256 character URL-safe webhook secret in production. |
| `TELEGRAM_REDIS_URL` | (empty) | Required shared Redis URL in production for one-time callbacks and guest quota. |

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
curl -X POST http://127.0.0.1:8080/api/v1/cookies \
  -H 'Content-Type: application/json' \
  -d '{"domain":"instagram.com","cookies":"sessionid=...; csrftoken=..."}'

# With API key (if INTERNAL_API_KEY is set):
curl -X POST http://127.0.0.1:8080/api/v1/cookies \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer your-secret-key' \
  -d '{"domain":"instagram.com","cookies":"sessionid=...; csrftoken=..."}'

# List (values hidden)
curl http://127.0.0.1:8080/api/v1/cookies

# Remove
curl -X DELETE http://127.0.0.1:8080/api/v1/cookies/<id>
```

Get cookies from browser DevTools → Application → Cookies:
- **Instagram**: `sessionid` + `csrftoken`
- **Facebook**: `c_user` + `xs`

## API Endpoints

### Public (client-facing)

| Method | Path | Purpose | Auth |
|--------|------|---------|------|
| `GET` | `/health` | Status, version, memory, uptime | None |
| `GET` | `/api/v1/openapi.json` | OpenAPI 3.0 spec (machine-readable) | None |
| `POST` | `/api/v1/extract` | Extract media from URL | Optional `X-User-API-Key` |
| `POST` | `/api/v1/download` | Start download task | Optional `X-User-API-Key` |
| `GET` | `/api/v1/download/{id}` | Task status | Optional `X-User-API-Key` |
| `DELETE` | `/api/v1/download/{id}` | Cancel download | Optional `X-User-API-Key` |
| `GET` | `/api/v1/download/{id}/file` | Stream completed file | Optional `X-User-API-Key` |
| `POST` | `/api/v1/merge` | Merge video + audio (requires ffmpeg) | Optional `X-User-API-Key` |
| `POST` | `/api/v1/convert` | Convert format (requires ffmpeg) | Optional `X-User-API-Key` |

### User API-key lifecycle

| Method | Path | Purpose | Auth |
|--------|------|---------|------|
| `POST` | `/api/v1/auth/keys` | Generate an additional API key | `X-User-API-Key` (strict) |
| `GET` | `/api/v1/auth/keys` | List API keys | `X-User-API-Key` (strict) |
| `DELETE` | `/api/v1/auth/keys/{id}` | Revoke an API key | `X-User-API-Key` (strict) |

API keys are issued through the DownAria console; the server-controlled issuance route is not part of the public API.

### Server-managed endpoints

| Method | Path | Purpose | Auth |
|--------|------|---------|------|
| `POST` | `/api/v1/cookies` | Add cookie account | Loopback or `INTERNAL_API_KEY` |
| `GET` | `/api/v1/cookies` | List cookie accounts | Loopback or `INTERNAL_API_KEY` |
| `DELETE` | `/api/v1/cookies/{id}` | Remove cookie account | Loopback or `INTERNAL_API_KEY` |

## Authentication

Two distinct key types, two distinct trust boundaries:

### Server-to-server HMAC signing

Nuxt signs its private `/api/v1/web/*` and `/api/v1/internal/operator/*` upstream calls with `HMAC_SECRET`. HMAC V2 binds the canonical method, path, query, timestamp, nonce, raw-body hash, trusted web channel, account ID, and (for operator routes) operator role. A valid signature is required before the backend consumes the nonce. This secret never reaches browser or programmatic clients.

### Public programmatic auth (`X-User-API-Key`)

Optional header on every media endpoint. Per-user credential issued via the
DownAria web console (registration is web-only). Charged to one of these quotas:

When `ACCOUNTS_ENABLED=true`, each key resolves one canonical account. Every authenticated web request, linked Telegram request, and API-key request consumes that account's **single UTC daily allowance**, whose entitlement is stored in PostgreSQL. Channel counts are attribution only; no key or channel has a separate allowance. The bounded database-backed guest policy is seeded at **20 usage units per UTC day** (ten ordinary extract-plus-download flows). Extract costs 1, download costs 1, merge costs 0, and a validated cached extract costs 0; unusable cache entries are evicted and billed as fresh extracts. Quotas reset at 00:00 UTC. External programmatic users use only `X-User-API-Key` (or no header at all for guest); they never receive the internal HMAC signing secret.

## Account platform and Telegram deployment

Enable the account platform only after Nuxt and FetchMoona use the **same** PostgreSQL database. Startup applies additive schema migrations and idempotently backfills one `accounts` row per existing `console_users` row. Account billing fails closed when its database or telemetry pepper is unavailable; it never silently downgrades account traffic to unlimited guest access.

Run Telegram separately from the public API process:

```bash
go run ./cmd/telegram-bot
```

Use explicit `APP_ENV=development` only for local polling. Production requires HTTPS webhook configuration, a rotated BotFather token, and reachable Redis. Redis owns one-time callback state and the unlinked Telegram guest quota across replicas. The bot calls the shared Go extraction/download core directly; it never calls FetchMoona's public HTTP API or exposes source/CDN URLs, task paths, keys, cookies, HMAC data, or raw telemetry secrets.

## Development

```bash
go test ./...     # 17 packages
go vet ./...      # static analysis
gofmt -l .        # formatting check
```

See [AGENTS.md](AGENTS.md) for architecture and coding conventions.
