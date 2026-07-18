# AGENTS.md — FetchMoona-go v4

## Multi Brain — read first

Before meaningful work, read `../.multibrain/session.md`, then only the relevant files under `../.multibrain/indexes/`. Follow deep context pointers selectively. After meaningful work, add a concise newest-first index entry and a context file only when details improve handoff quality.

## Scope

FetchMoona-go is the active canonical backend for `../DownAria-nx/`: accounts, quota, API keys, extraction/download, operator telemetry, and in-process Telegram. `../DownAria/` is legacy read-only reference and must not be modified or treated as a consumer.

One binary and one shared `internal/downloader.Service` are mandatory. Browser, programmatic API, and Telegram are transports over the same capabilities; never create parallel media engines or account stores.

## Stack

- Go 1.24+, standard `net/http` routing
- PostgreSQL via `pgx/v5` for canonical accounts, plans, keys, usage, integrations, audits
- Redis for production Telegram callbacks/guest quota and HMAC nonce sharing where configured
- `bogdanfinn/tls-client` browser fingerprinting
- Native providers plus yt-dlp fallback
- ffmpeg for merge/convert
- `log/slog` with tint/JSON output

## Commands

```sh
go run ./cmd/fetchmoona       # default port 8080
go build ./...
go vet ./...
gofmt -l .
```

Repository convention prohibits adding internal Go `*_test.go`. Verify with build/vet and external contract tests unless maintainers explicitly change that rule. Do not stop user-owned 3010/8080 processes and do not push unless requested.

## Capability architecture

```text
cmd/fetchmoona/main.go        thin delegation to internal/app composition root
internal/
├── server/                   configuration, lifecycle, HTTP runtime
├── accounts/                 auth, users, plans, quota, keys, integrations, audits
├── browser/                  outbound browser client and cookie pool
├── downloader/               shared Service façade and media policy
│   └── engine/               transfers, artifacts, ffmpeg operations
├── providers/                native providers and yt-dlp fallback
└── transport/
    ├── http/                 public API, HMAC web/operator ingress, cookies
    └── telegram/             webhook/polling and media delivery
```

Keep Go file count low and ownership strong. Multi-word Go filenames use snake_case. Do not introduce global `utils`, `helpers`, `common`, or resurrect `internal/api` as a dumping ground.

## Consumer boundaries

```text
Browser -> Nuxt /api/web/* -> HMAC V2 -> /v1/web/*
API client -> /v1/* + X-User-API-Key
Telegram -> transport/telegram -> downloader.Service in process
```

Telegram never calls Nuxt or localhost HTTP. Nuxt never accesses PostgreSQL directly.

## Routes

Programmatic media:

- `POST /v1/extract`
- `POST /v1/download`
- `GET|DELETE /v1/download/{id}`
- `GET /v1/download/{id}/file`
- `POST /v1/merge`
- `POST /v1/convert`

Browser media equivalents live under `/v1/web/*`. Account/auth endpoints are `/v1/web/auth/*` and `/v1/web/account/*`. Operator endpoints are `/v1/internal/operator/*`. Cookie administration is `/v1/cookies*`. Telegram webhook is `/webhook/telegram`.

## Accounts and auth

Go is canonical account authority.

- Domain roles: `user|moderator|admin`; user entitlement is plan `free|premium|max`.
- Nuxt maps `user + plan` into its session role; do not change Go domain roles to frontend plan names.
- Password login accepts username or email identifier.
- OAuth provider subject is primary identity.
- Verified-email equality never silently links an existing account. Return `oauth_link_consent_required` until explicit consent is supplied.
- Registration defaults enabled; both services must be set false to close sign-ups.
- Disposable domains use only `github.com/billionverify/disposable`; no manual lists, env denylists, DNS/MX heuristics, or runtime external API.
- Plus aliases and local-part dots are separate account policy, not disposable-domain data.

## Plans, API keys, and quota

- Plans: `free|premium|max`
- Usage channels: `web|api|telegram`
- API keys: free none, premium max 2, max max 5
- Raw API key is returned only on create/rotate
- **Reset window**: 6 hours rolling from first use (`window_start = now()`), not UTC midnight.

### Quota matrix

| State | Web | Telegram | Storage |
|---|---|---|---|
| Guest (anon web) | 12 | — | `guest_usage` (Postgres) |
| Telegram unlinked | — | 30 | Redis (`fetchmoona:telegram:guest-quota:<id>`, 6h TTL) |
| Free | 30 | 50 (if linked) | `user_usage` (Postgres) |
| Premium | 1000 | 1000 | `user_usage` |
| Max | 5000 | 5000 | `user_usage` |

`user_usage` carries per-channel counters (`web_used`, `telegram_used`, `api_used`) and a single `window_start` for the rolling window. Channels are independent — they do not share a pool. `consumeTx` charges the relevant channel only, and the WHERE clause on the UPSERT resets the window when `window_start + 6h <= now()`.

Only extract consumes one daily unit. `accounts.operationCosts` must contain only `extract`. Public download/status/file/merge/convert use `PublicIdentity()` so channel, account, API-key attribution, ownership, and resource/rate limits remain without quota charge. Quota exhaustion is HTTP 402; HTTP 429 is rate limiting.

## HMAC and transport security

Nuxt HMAC V2 binds canonical method, path, query, timestamp, nonce, raw-body hash, trusted web channel, account ID, and operator role. `HMAC_SECRET` must match Nuxt `FETCHMOONA_HMAC_SECRET`.

- Operator routes require verified HMAC operator context; public API keys and browser role headers are never sufficient.
- Cookie administration stays loopback-only unless `INTERNAL_API_KEY` is configured.
- Validate every user-supplied URL and every redirect hop against SSRF policy, including `audio_url`.
- Keep ffmpeg inputs protocol-safe and paths workspace-owned.
- Never expose internal errors or secrets to clients; log details and return stable public codes.

## Downloader and artifacts

- `downloader.Service` is the only transport-facing media façade.
- Preserve source URL/Referer requirements for CDN downloads.
- Split formats carry `needs_merge` and `audio_url`; download must merge through ffmpeg when selected.
- Convert remains quota-free but resource/rate limited.
- Clean temporary and oversized artifacts on every terminal path.
- Readiness should represent real dependencies; current yt-dlp executable readiness remains an open operational improvement.

## Telegram

- Runs inside the unified binary.
- Built on `gopkg.in/telebot.v4` v4.0.0-beta.10. The `Client` struct in `internal/transport/telegram` wraps `*telebot.Bot`; update types live alongside telebot types without leaking them to the dispatcher.
- Production uses secret-verified webhook; development uses long polling. The runtime writes its registration/polling state directly to the shared `ReadinessDeps.BotTelegramReachable` atomic used by `/health/ready`.
- `telegram_identities.language` is the canonical locale preference. Language callbacks persist it, subsequent updates resolve it before replying, and the selected chat command menu is synchronized through `setMyCommands`. Command-menu synchronization is best-effort presentation and must never make the bot unready.
- **Menu auto-sync on every deploy**: `Runtime.SyncCommandMenu(ctx)` is called from `server.go` `newTelegram` after the runtime is built. Each startup re-pushes the command menu in the default scope plus `id` and `en` locales, so deploys always refresh the bot menu without manual intervention. Never let a `setMyCommands` failure block the webhook.
- Quota window is 6 hours rolling from first use (`window_start = now()`), not UTC midnight. See "Quota contract" below for the matrix.
- Normal URL flow automatically ranks highest quality by height, width, declared size, then label.
- If the artifact exceeds 50 MB, clean it and retry once using the best SD candidate.
- `sendVideo` for video MIME; `sendDocument` otherwise.
- Captions drop author by design. Instagram captions wrap in `<expandable_blockquote>` so long text collapses by default.
- Media inline keyboard uses a 1 / 2-3 grid: Row 1 is `🎧 Convert to MP3` callback (server-side ffmpeg convert); Row 2 is alternative-quality URL button side-by-side with `Origin URL`.
- Bot copy is bilingual (`id` + `en`); friendly multi-line for status/error/help; single-line for progress. Any new copyKey must pass the `TestFriendlyMessagesAreMultiLine` and `TestProgressMessagesStaySingleLine` invariants. See `docs/bot-breakdown.md` for the full message matrix and ASCII layouts.
- Quota-exceeded reply embeds a human-readable countdown to the next reset window via `quotaExceededMessage(locale, resetAt)`. Preserve `Quota.ResetAt` in `ErrQuotaExceeded` paths so the countdown stays accurate.
- Legacy quality callbacks remain only for previously issued callback tokens; normal flow must not issue new quality callbacks.

## Runtime dependencies

- ffmpeg is required for merge/convert and high-quality YouTube split streams.
- yt-dlp enables YouTube/universal extraction; Deno is the recommended JS runtime.
- Docker installs nightly yt-dlp, Deno, and compatible curl_cffi.
- Local development must install those explicitly and restart the Go process.
- `YTDLP_PATH` may override executable discovery.

## Conventions

- Fix behavior at capability ownership, not in transport special cases.
- Clean cutover: migrate all callers; no deprecated aliases or compatibility shims.
- Use snake_case for multi-word Go filenames.
- Errors: `"package: what happened, actionable context"` internally; stable generic errors externally.
- Lifecycle events only at INFO; outgoing HTTP only on error/warn.
- No nil errors, no fake fallbacks, no placeholder implementations.
- Never print or commit `.env`, database credentials, Telegram secrets, OAuth credentials, account passwords, raw API keys, or HMAC/JWT material.
