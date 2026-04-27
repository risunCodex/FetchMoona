# Fetchmoona

[![Version](https://img.shields.io/badge/version-2.2.0-blue)](./CHANGELOG.md)
[![Go](https://img.shields.io/badge/Go-1.21+-00ADD8?logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/license-GPL--3.0-blue)](./LICENSE)

Fetchmoona is a Go service for extracting media metadata and producing downloadable artifacts from supported social URLs through a unified JSON API.

## What It Does

- native-first extraction for owned platforms like Twitter/X
- universal extraction and source selection through `yt-dlp`
- synchronous `download`, `convert`, and `merge` endpoints, with `/download` as the primary smart artifact endpoint
- asynchronous jobs with persisted manifests and artifact fetch endpoints used as the follow-up path when `/download` returns `202`
- split route security: `/api/v1/*` can require API key via database setting, `/api/v1/web/*` for trusted DownAria web traffic
- structured error model, health reporting, and runtime safeguards
- pretty terminal logging mode with startup banner for interactive runs
- Unicode-safe filenames and attachment headers with ASCII fallback

## Current Internal Layout

```text
internal/
├── api/
├── auth/
├── config/
├── extract/
├── logging/
├── media/
├── outbound/
├── platform/
└── storage/
```

## Run

```bash
go run ./cmd/fetchmoona
```

## Documentation

- API routes and async flow are summarized in this README and `AGENTS.md`
- Authentication:
  - `/api/v1/*` can require API key via `X-API-Key` when `system.settings['fetchmoona.api_key_required']` is `true`
  - `/api/v1/web/*` requires HMAC signed DownAria headers (`X-DA-*`)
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
- HTTP route rate limits are loaded from DB table `public.rate_limit_rules` (managed from DownAria admin)
- outbound protection is based on blocked/private network rejection plus redirect revalidation, not per-platform allowlists
- extraction cache uses shorter TTLs for signed or ephemeral source URLs
- merge outputs are validated with `ffprobe`
- merge requests include output-quality sanity checks against the requested target
- async artifacts are stored with TTL and quota cleanup
- `/health` caches temp-storage tree stats briefly so repeated health checks stay bounded
- when sharing the DownAria Postgres database, Fetchmoona validates API keys from `accounts.api_keys` and writes usage analytics to `metrics.events` and `metrics.daily_stats`
- the Telegram bot runs with long polling and uses `BOT_REDIS_URL`/`BOT_REDIS_PASSWORD` only for optional Redis-backed bot rate limits

## Test

```bash
go test ./...
```
