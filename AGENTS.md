# AGENTS.md — FetchMoona-go v3

## Multi Brain — Read First

Before starting work, read `../.multibrain/session.md` (parent workspace index).
Open only the relevant index under `../.multibrain/indexes/` for your task.
After meaningful work, append a concise entry to the relevant index and update
`session.md` if you created a new index. Full context goes in
`../.multibrain/context/` — keep sub-index entries short with `->` pointers.

## Project

Media extraction and download backend for DownAria. REST API with 7 native
platform extractors + yt-dlp universal fallback, full Chrome HTTP/2 fingerprinting
via bogdanfinn/tls-client, hardened against SSRF/injection/DoS.

## Stack

- Go 1.24+, `net/http` (Go 1.22+ routing, no framework)
- `log/slog` structured logging (`tint` pretty / JSON)
- `bogdanfinn/tls-client` — full Chrome/Firefox fingerprint (TLS + HTTP/2 SETTINGS + ALPN/ALPS)
- PostgreSQL (accounts, quota, telemetry) via `jackc/pgx/v5`
- Redis (production Telegram bot, HMAC nonces) via `redis/go-redis/v9`

## Commands

```sh
# Run
go run ./cmd/fetchmoona

# Build
go build ./cmd/fetchmoona

# Tests
go test ./...

# Static analysis
go vet ./...
gofmt -l .
```

## Architecture

```
cmd/fetchmoona/main.go         wiring: config → accounts → cache → registry → engine → server + telegram runtime
internal/
  api/                         router, middleware, handlers, auth system:
                                 extract, download, merge, convert, cookies, health
                                 account_web.go (console account endpoints)
                                 operator_runtime.go (runtime monitoring)
                                 mounts Telegram webhook handler on /webhook/telegram
  accounts/                    PostgreSQL user identity, quota, keys, Telegram, telemetry
  cache/                       in-memory LRU cache with TTL
  config/                      env-driven Config with defaults
  download/                    chunked downloader: task, retry, progress, chunk, engine
  extract/                     Result/MediaItem types, Extractor interface, Registry
  platform/                    one package per platform extractor (twitter, facebook, etc.)
  telegram/                    Telegram bot runtime (client, webhook, callbacks, commands)
                                 Handler() returns webhook handler for mounting on external server
                                 Run() manages webhook registration/polling without its own HTTP server
  httpx/                       tls-client fluent HTTP + cookie pool
  media/                       shared utilities: format, quality, filename, probe
  security/                    SSRF validation, safe paths, safe filenames
  workspace/                  temp dir lifecycle, cleanup
```

## API Endpoints

### Public programmatic (`/v1/*`)

| Method | Path                              | Purpose                        |
|--------|-----------------------------------|--------------------------------|
| GET    | /health                           | status, version, memory, uptime |
| GET    | /v1/openapi.json                  | OpenAPI 3.0 specification      |

### Nuxt upstream (server-to-server HMAC V2)

| Method | Path | Purpose |
|--------|------|---------|
| * | /v1/web/* | HMAC V2-authenticated browser-web proxy operations |
| * | /v1/internal/operator/* | HMAC V2-authenticated canonical runtime monitoring |

### Internal (server management, loopback or INTERNAL_API_KEY)

| Method | Path                              | Purpose                        |
|--------|-----------------------------------|--------------------------------|
| POST   | /v1/cookies                       | `{domain, cookies}`            |
| GET    | /v1/cookies                       | list accounts + health         |
| DELETE | /v1/cookies/{id}                  | remove account                 |

### Telegram Webhook (independent trust boundary)
| Method | Path |
|---|---|
| POST | /webhook/telegram |

## Authentication

### Server-to-server HMAC (`internal/api/auth.go`)

Nuxt signs its private `/v1/web/*` and `/v1/internal/operator/*` upstream calls with `HMAC_SECRET`. HMAC V2 binds the canonical method, path, query, timestamp, nonce, raw-body hash, trusted web channel, account ID, and operator role. The backend verifies the signature before atomically consuming the one-time nonce.

| Header | Protection |
|---|---|
| `X-Timestamp` | Rejects requests outside `HMAC_MAX_AGE` |
| `X-Nonce` | 16 random bytes encoded as 32 lowercase hex; rejects replays |
| `X-Signature` | Binds method, path, query, and exact request body to `HMAC_SECRET` |

### Account platform

Canonical PostgreSQL accounts owned by Go (`internal/accounts/`). Single `users` table (merged `console_users` + `accounts`). Nuxt is a pure HTTP consumer — no direct Postgres access for identity.

## Environment Variables

### Required for account mode

| Variable | Description |
|----------|-------------|
| `DATABASE_URL` | PostgreSQL connection string |
| `ACCOUNT_TELEMETRY_PEPPER` | Private pepper for irreversible User-Agent clustering hash |
| `HMAC_SECRET` | Server-only HMAC-SHA256 signing secret (must match Nuxt `FETCHMOONA_HMAC_SECRET`) |

### Required for Telegram production

| Variable | Description |
|----------|-------------|
| `TELEGRAM_BOT_TOKEN` | Rotated BotFather token |
| `TELEGRAM_WEBHOOK_URL` | HTTPS webhook endpoint |
| `TELEGRAM_WEBHOOK_SECRET` | 32–256 character URL-safe webhook secret |
| `TELEGRAM_REDIS_URL` | Shared Redis URL for callbacks and guest quota |

### Optional

| Variable | Default | Description |
|----------|---------|-------------|
| `HOST` | `127.0.0.1` | Bind address |
| `PORT` | `8080` | Listen port |
| `ALLOWED_ORIGIN` | (empty) | Strict CORS origin (empty = wildcard `*`) |
| `INTERNAL_API_KEY` | (none) | Bearer credential for `/v1/cookies` endpoints |

## Database Schema

Go owns all PostgreSQL schema via `internal/accounts/migrations.go`. Single additive DDL creates 10 tables:

- `users` (canonical identity)
- `user_api_keys`, `user_daily_usage`
- `guest_daily_usage`
- `telegram_identities`, `telegram_link_codes`
- `usage_events`, `audit_events`
- `runtime_tasks`, `runtime_events`

Migration is idempotent with transaction-scoped advisory lock.

## Docker

Multi-stage `Dockerfile` builds the unified `fetchmoona` binary (API + Telegram webhook):

```sh
docker compose up -d --build    # build + start unified service (port 8080)
docker compose logs -f          # tail logs
docker compose down             # stop + remove
```

## Telegram Bot

Integrated into the main API server. When `TELEGRAM_BOT_TOKEN` is set:
- Production uses webhook at `/webhook/telegram` (secret-verified, body-limited) on the primary API listener (port 8080)
- Development uses long polling (webhooks forbidden in dev)
- Bot calls the shared Go extractor/download core directly (no public HTTP API)
- Requires Redis (`TELEGRAM_REDIS_URL`) for one-time callbacks + guest quota in production
- Webhook handler mounted with independent trust boundary (no HMAC/CORS/general browser rate limiting)

## Conventions

- Files stay under ~300 lines; split by concern
- Error messages: `"package: what happened, actionable context"`
- No nil errors — always return descriptive error or valid result
- **Never expose internal errors to clients** — log detailed error, return generic message
- SSRF validation on ALL user-supplied URLs
- All platform extractors MUST use shared helpers from `media/`, `extract/`, `security/`
- Logging: only lifecycle events at INFO; outgoing HTTP only logged on error (WRN)

## Testing

```sh
go test ./...                              # all 22 packages
go test ./internal/api/ -v                 # API tests
go test ./internal/accounts/ -v            # account tests
go vet ./...                               # static analysis
```

## Known Limitations

See README.md for platform-specific limitations (Pixiv CDN HEAD requests, Facebook CDN URL expiration, Instagram rate limiting, Twitter guest token rotation, yt-dlp subprocess independence, curl_cffi version constraint).
