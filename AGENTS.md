# FetchMoona-go — Agent Guide

## Scope and source of truth

FetchMoona-go is the active canonical backend for `../DownAria-nx/`. It owns
accounts, quotas, API keys, extraction/download, operator runtime data, and the
in-process Telegram bot. `../DownAria/` is legacy read-only reference; do not
modify it and do not treat it as a live consumer.

Read `../.multibrain/session.md` before meaningful work, then the relevant
bucket under `../.multibrain/indexes/`. Add concise handoff context only after
meaningful completed work.

## Architecture

One binary and one shared `internal/downloader.Service` are mandatory. Browser,
API, and Telegram are transport adapters over the same capability boundary.
Never add a second media engine, account store, or Telegram-to-localhost HTTP
hop.

```text
cmd/fetchmoona → internal/server composition root
├── accounts/              identity, auth, quota, API keys, Telegram integration, runtime projections
│   ├── types.go           shared domain types, validation errors, pure utilities
│   ├── store.go           Store struct, pool config, migrations, cursor signing, user CRUD
│   ├── auth.go            registration, OAuth, login, session authority, user list
│   ├── apikeys.go         API key CRUD + last-seen write coalescer
│   ├── quota.go           quota consumption, usage events, idempotency
│   ├── telegram.go        Telegram callbacks, identities, link codes, update reservations
│   └── retention.go       bounded batch cleanup sweeps
├── browser/               tls-client and server-owned cookie pool
├── downloader/            extraction cache/singleflight, SSRF validation, provider executor, billing
│   └── engine/            task lifecycle, HTTP/Range transfer, FFmpeg, artifacts, leases
│       ├── engine.go      core Engine struct, Start, Shutdown, disk admission
│       ├── tracker.go     ProgressTracker, subscriber hub, stats, eviction
│       ├── transfer.go    HTTP range download, chunk planning, assembly
│       ├── ffmpeg.go      merge/convert via ffmpeg subprocess
│       └── artifact.go    artifact leases, cleanup, resource limits
├── providers/             seven native providers + universal yt-dlp fallback
└── transport/
    ├── http/              public API, HMAC web/operator ingress, health, cookies
    │   ├── http.go        handler registration, middleware chain
    │   ├── public.go      public ingest endpoints
    │   ├── accounts.go    account self-serve routes
    │   ├── internal.go    operator/admin routes
    │   ├── downloader.go  download/status/SSE routes
    │   ├── hmac.go        HMAC verification middleware
    │   ├── auth.go        rate limiting, request auth, ingress hardening
    │   ├── strict_decode.go   generic strict JSON decoder
    │   └── typed_errors.go    domain error types
    └── telegram/          Telebot v4 webhook/polling and media delivery
        ├── transport.go   Runtime, webhook setup, Run loop
        ├── adapter.go     Actor, Account, Quota, domain model, delivery adapters
        ├── commands.go    command dispatch: /start, /help, /status, /link, /download
        ├── delivery.go    sendPhoto, sendDocument, sendMediaGroup, message editing
        └── helpers.go     retry with backoff, progress coalescing, message formatting
```

```text
Browser → Nuxt /api/web/* → HMAC V2 → /v1/web/*
API client → /v1/* + X-User-API-Key
Telegram → transport/telegram → downloader.Service in process
```

Nuxt does not access PostgreSQL directly. Telegram does not call Nuxt or this
service’s public HTTP endpoints.

## Stack

- Go 1.24+
- PostgreSQL via `pgx/v5`
- `bogdanfinn/tls-client` for outbound browser behavior
- Native providers with `yt-dlp` fallback
- ffmpeg/ffprobe for merge, conversion, and stream verification
- `gopkg.in/telebot.v4` v4.0.0-beta.10
- `log/slog` with pretty or JSON handlers

## Work discipline

```bash
go run ./cmd/fetchmoona
go build ./...
gofmt -w <changed-go-files>
go test ./...
go vet ./...
```

Add or update focused internal Go tests for observable behavior changes. Match
existing test style; do not use source-text tests. Do not stop user-owned
processes on ports `3010` or `8080`. Do not push unless the user explicitly
requests it.

Use snake_case for multi-word Go filenames. Keep ownership strong; do not add
`utils`, `helpers`, `common`, or a dumping-ground package.

## Core security and account rules

- Go is the canonical account authority. Domain roles are `user|moderator|admin`;
  entitlement plans are `free|premium|max`.
- Password login accepts username or email. OAuth identity is provider subject.
  Verified email equality never silently links an existing account.
- Raw API keys are shown only on create/rotate and stored as hashes.
- HMAC V2 binds canonical method, path, query, timestamp, nonce, raw-body hash,
  trusted channel, account ID, and operator role where applicable.
- HMAC nonce replay state is currently in-process; it is not Redis-backed.
- Cookie administration is loopback-only unless `INTERNAL_API_KEY` is set.
- Validate every remote URL and redirect hop under SSRF policy, including audio
  URLs, cached media URLs, and conversion sources. Keep ffmpeg inputs
  protocol-safe and workspace-owned.
- Never expose upstream URLs, bodies, credentials, raw errors, source paths,
  cookies, HMAC/JWT material, passwords, or API keys in public responses/logs.

## Plans, keys, and quota

Plans are `free|premium|max`. Active API-key limits are free `0`, premium `2`,
max `5`.

Usage channels are independent: `web`, `api`, and `telegram`. Each has a
rolling UTC calendar day that resets at `00:00 UTC`. A successful **cache miss** extraction
charges one unit only after usable media exists. A valid extraction cache hit
returns locally cached metadata, does not re-contact the source URL, and must
not charge quota. Failed, unsupported, no-media, download, status/file, merge,
and convert requests do not consume extract quota.

| State | Web | API | Telegram |
|---|---:|---:|---:|
| Guest web | 12 | — | — |
| Unlinked Telegram production guest | — | — | 30 |
| Free | 30 | 30 | 50 |
| Premium | 1000 | 1000 | 1000 |
| Max | 5000 | 5000 | 5000 |

Quota exhaustion is HTTP 402. HTTP 429 is rate limiting.

## HTTP routes

Public routes:

```text
GET  /health                 legacy aggregate
GET  /health/live            process liveness
GET  /health/ready           configured dependency readiness
GET  /v1/openapi.json
POST /v1/extract
POST /v1/download
GET|DELETE /v1/download/{id}
GET  /v1/download/{id}/file
POST /v1/merge
POST /v1/convert
POST|GET|DELETE /v1/cookies*
```

Private HMAC routes:

```text
/v1/web/extract, /download, /download/{id}, /download/{id}/file, /merge, /convert
/v1/web/auth/config, /register, /login, /oauth, /me, /profile, /password, /verify-password
/v1/web/account/usage, /activity, /telegram, /telegram/link-code, /telegram/link
/v1/web/account/keys, /keys/{id}/rotate, /keys/{id}
/v1/internal/operator/users/*
/v1/internal/operator/runtime/{tasks,events,metrics,health}  (when supported)
```

`/v1/web/account/usage` accepts a trusted guest web identity; other account
routes require a signed account identity. Cookie routes remain internal-only.

## Telegram

Telegram runs in the unified binary.

- `APP_ENV=development`: long polling only; webhook variables are forbidden;
  callbacks and guest quota are in memory (guest limit 3).
- `APP_ENV=production`: secret-verified HTTPS webhook at `/webhook/telegram`;
  PostgreSQL persists opaque callback actions (10-minute lifetime) and Redis
  persists the unlinked-Telegram guest quota (30 per six-hour rolling TTL).
  The user/global PostgreSQL quota (`user_usage`, `guest_usage`) is keyed on
  a `usage_date DATE` column and resets at `00:00 UTC`; production must
  use that schema, not the previous six-hour window.
- Redis callback stores exist as an implementation option but are not used by
  the production composition root. `TELEGRAM_REDIS_URL`, not `REDIS_URL`, is
  the endpoint used by production Telegram guest quota.
- `REDIS_URL` is currently validated as a production prerequisite despite not
  being injected into a runtime component. Do not pretend it shares HMAC or
  callback state.
- Startup synchronizes default, Indonesian, English, and allowlisted admin
  command menus. Admin private chats use `chat` scope, never `chat_member`
  scope; Telegram rejects the latter for private chats.
- Registered public commands: `/start`, `/help`, `/status`, `/link`, `/unlink`,
  `/sd <URL>`, `/showdesc`. Final result captions are hidden by default.
  `/showdesc` persists a per-Telegram-user opt-in that shows captions; invoke
  it again to hide them. `/admin` is only included in numeric `TELEGRAM_ADMIN_IDS` menus
  and server-authorized on every invocation.
- Direct URLs select best quality; `/sd` selects lowest available
  SD/lowest-resolution media. `/dl` does not exist.
- Preserve Bot API media semantics: video → `sendVideo`, image → `sendPhoto`,
  audio/MP3 → `sendAudio`, and an all-image multi-item result → photo media
  group. Identify downloaded artifacts with `IdentifyMediaFile` (magic bytes
  first, declared extension fallback). Gallery classification uses confirmed
  image identity only; video and mixed image/video results are never galleries.
  Never silently downgrade a failed media upload to a document.
- Concurrent extract requests for the same cache key share one upstream
  extraction and one quota charge through singleflight. Cached media URLs are
  revalidated against SSRF policy on hit. If a cache-hit delivery later fails
  because a signed CDN URL expired, evict that extract key and let the next
  request re-extract normally.
- MP3 callback buttons appear only for extractor-declared video. Persisted
  callbacks atomically become `processing`, conversion runs off the webhook
  request path, and a dedicated `AudioURL` is preferred over a video-only URL.
- Final extracted-media captions use safe Telegram HTML blockquotes; complete
  `**bold**` pairs render bold. Status, help, errors, and ordinary menus remain
  plain text.
- Admin bypass is Telegram-quota-only. It cannot alter a database account,
  grant API keys, or perform destructive chat operations.

## Runtime configuration

Production validates `ACCOUNTS_ENABLED=true`, `DATABASE_URL`,
`ACCOUNT_TELEMETRY_PEPPER`, `HMAC_KEYRING`, `HMAC_ACTIVE_KID`, and `REDIS_URL`. Enabling Telegram
in production additionally requires `TELEGRAM_REDIS_URL`, an absolute HTTPS
`TELEGRAM_WEBHOOK_URL`, and a 32–256 URL-safe `TELEGRAM_WEBHOOK_SECRET`.

Use only Redis-protocol `redis://` or `rediss://` endpoints. Upstash REST
`https://` URLs are incompatible with this TCP client.

## Change strategy

Fix behavior at its capability owner, not with transport-specific patches.
Make clean cutovers: migrate every caller and leave no stale aliases or fake
fallbacks. Clean temporary and oversized artifacts on every terminal path.
Keep readiness meaningful for configured dependencies.
