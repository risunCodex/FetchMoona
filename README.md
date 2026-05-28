# Fetchmoona

[![Version](https://img.shields.io/badge/version-2.4.0-blue)](./CHANGELOG.md)
[![Go](https://img.shields.io/badge/Go-1.21+-00ADD8?logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/license-GPL--3.0-blue)](./LICENSE)

Fetchmoona is a Go service for extracting media metadata and producing downloadable artifacts from supported social URLs through a unified JSON API.

## What It Does

- native-first extraction for owned platforms like Twitter/X
- universal extraction and source selection through `yt-dlp`
- synchronous `download`, `convert`, and `merge` endpoints, with `/download` as the primary smart artifact endpoint
- asynchronous jobs with priority queue, deduplication, persisted manifests, and artifact fetch endpoints
- split route security: `/api/v1/*` stays anonymous by default, but switches to DB-backed `X-API-Key` enforcement when `public.system_config['fetchmoona.api_key_required']` is true; `/api/v1/web/*` stays HMAC-protected for trusted DownAria web traffic
- optional single-binary mode: the main `fetchmoona` process can also run the Telegram bot in the same container/process
- per-platform circuit breaker protection for external API calls
- hybrid Redis with automatic in-memory fallback for rate limiting, nonce store, and bot sessions
- structured error model, health reporting, and runtime safeguards
- graceful shutdown with connection draining
- pretty terminal logging mode with startup banner for interactive runs
- Unicode-safe filenames and attachment headers with ASCII fallback

## Current Internal Layout

```text
internal/
├── api/           # HTTP handlers, envelopes, health, async job routing
├── bot/           # Telegram bot handlers, services, config, models, i18n
├── botapp/        # Bot runtime wiring, webhook/polling, graceful shutdown
├── config/        # Server config loading from env vars
├── database/      # Shared pgxpool factory
├── extract/       # Shared extract pipeline, normalization, cache
├── httputil/      # HTTP client helpers, URL utilities, size probing
├── logging/       # Structured logging setup
├── media/         # Download, select, merge, convert orchestration
├── outbound/      # SSRF guard and outbound HTTP client
├── platform/      # Native/generic extractors with circuit breaker
├── requestctx/    # Request-scoped context values
├── runtime/       # Temp root, stats path, process env helpers
├── storage/       # Jobs, artifacts, priority queue
└── usage/         # DB-backed usage, API keys, rate limits, availability
```

## Run

```bash
go run ./cmd/fetchmoona
```

### Single-Binary Bot Mode

- `cmd/fetchmoona` is the primary production entrypoint.
- If `TELEGRAM_BOT_TOKEN` and `DATABASE_URL` are both set, the same `fetchmoona` process also starts the Telegram bot automatically.
- You can override this behavior with:
  - `FETCHMOONA_RUN_BOT=true` to force bot startup
  - `FETCHMOONA_RUN_BOT=false` to disable bot startup even when bot credentials are present
- Delivery mode is resolved automatically:
  - webhook mode in production-like environments when `TELEGRAM_WEBHOOK_URL` is set
  - long polling in local/dev when webhook config is absent
- `go run ./cmd/bot` is kept as a standalone helper entrypoint for debugging, troubleshooting, or intentionally separate bot deployments. It supports polling mode only.
- For normal Docker and production deployments, prefer `cmd/fetchmoona` and let it own backend + bot lifecycle together.
- Fetchmoona server still runs without core DB tables for media routes.
- Telegram bot auto-start still requires both `TELEGRAM_BOT_TOKEN` and `DATABASE_URL`.

## Documentation

- API routes and async flow are summarized in this README and `AGENTS.md`
- Authentication:
  - `/api/v1/*` is anonymous in media-only mode, or DB-enforced with `X-API-Key` when `public.system_config['fetchmoona.api_key_required']` is enabled
  - `/api/v1/web/*` requires HMAC signed DownAria headers (`X-DA-Timestamp`, `X-DA-Nonce`, `X-DA-Signature`; optional `X-DA-User-Id`)
- Environment defaults and optional knobs are documented in `.env.example`

## Key Runtime Notes

- native extractors always own their URLs first
- `yt-dlp` does not override native extractor ownership
- primary client flow is `extract -> download`; `/download` automatically escalates to merge, convert, or async job mode when needed
- when `/download` returns `202 Accepted`, clients should poll the returned job URLs instead of creating jobs manually first
- native media downloads use pooled Go HTTP via `grab`
- outbound HTTP uses a guarded pooled client; pool size and response-header timeout can be tuned with `OUTBOUND_*` environment variables
- direct hot-link sources can carry `Referer`/`Origin`, are preflighted before full download, and may fall back to `yt-dlp` when stale
- request cookies are validated against real request hosts and never forwarded across host boundaries
- Facebook extraction uses target-block scanning for videos/posts/stories and keeps image/video sources typed separately
- Instagram extraction uses public GraphQL first, then cookie-backed Internal API fallback; stories require an authenticated cookie
- outbound protection is based on blocked/private network rejection plus redirect revalidation, not per-platform allowlists
- extraction cache uses shorter TTLs for signed or ephemeral source URLs
- merge outputs are validated with `ffprobe`
- merge requests include output-quality sanity checks against the requested target
- async artifacts are stored with TTL and quota cleanup
- `/health` caches temp-storage tree stats briefly so repeated health checks stay bounded
- when `DATABASE_URL` is configured and the core backend tables are present, Fetchmoona also validates API keys from `public.api_keys`, loads DB-backed route limits from `public.rate_limit_rules`, and records usage analytics into `public.events` plus `public.daily_stats`
- when the Telegram bot is enabled, it uses the same `DATABASE_URL` for bot user/referral/event tables
- Telegram bot-only DB flows use `public.users`, `public.referral_codes`, `public.referral_redemptions`, and `public.events`
- Telegram bot download-choice sessions are stored in Redis via `BOT_REDIS_URL` with automatic in-memory LRU fallback when Redis is unavailable
- `BOT_REDIS_URL` backs bot sessions and rate limiting via a single shared go-redis client; `UPSTASH_REDIS_REST_URL`/`UPSTASH_REDIS_REST_TOKEN` are no longer used

## Database Ownership

- Server runtime:
  - no core database tables required for extract/download/merge/convert
  - with `DATABASE_URL` plus core backend tables, runtime also uses `public.api_keys`, `public.system_config`, `public.rate_limit_rules`, `public.events`, `public.daily_stats`, `public.system_stats`, and `public.users`
  - `public.system_config` is part of the core shared schema and stores dynamic API-key, availability, and runtime config
- Bot-only tables:
  - `public.users`
  - `public.referral_codes`
  - `public.referral_redemptions`
  - `public.events`

## Test

```bash
go test ./...
```
