# FetchMoona-go

The Go backend for DownAria. It provides one shared media engine for the web
app, API clients, and the integrated Telegram bot.

```text
Browser → DownAria-nx /api/web/* → HMAC V2 → FetchMoona /v1/web/*
API client → FetchMoona /v1/* + X-User-API-Key
Telegram → FetchMoona telegram transport → shared downloader.Service
```

`../DownAria/` is legacy reference-only.

## Features

- Native extraction for Facebook, Instagram, Pinterest, Pixiv, Threads,
  TikTok, and Twitter/X, with yt-dlp fallback for YouTube and other sites.
- PostgreSQL accounts, API keys, Telegram links, and independent six-hour
  `web`, `api`, and `telegram` quota windows.
- Valid extraction-cache hits return locally without source re-requests or
  quota deduction.
- Download tasks, split-stream merging, format conversion, bounded artifacts,
  source-aware headers, and ffmpeg integration.
- Telegram native media delivery: video, photo, audio/MP3, and galleries.
  Final results can offer MP3 conversion and use durable PostgreSQL callbacks.
- HMAC-protected web/account/operator routes, API-key programmatic access,
  health checks, structured logs, and graceful shutdown.

## Requirements

- Go 1.24+
- PostgreSQL when accounts are enabled; mandatory in production
- Redis-protocol endpoint (`redis://` or `rediss://`) for production Telegram
  guest quota
- ffmpeg/ffprobe for merge and conversion
- yt-dlp for universal extraction

## Run locally

```bash
cd FetchMoona-go
cp .env.example .env             # PowerShell: Copy-Item .env.example .env
go run ./cmd/fetchmoona
```

Use another `PORT` if `8080` is already owned. Do not stop user-owned services.

```bash
go test ./...
go vet ./...
```

Copy `.env.example` for the full configuration template. Production requires
`ACCOUNTS_ENABLED=true`, `DATABASE_URL`, `ACCOUNT_TELEMETRY_PEPPER`,
`HMAC_SECRET`, and `REDIS_URL`. Enabling Telegram production mode additionally
requires `TELEGRAM_REDIS_URL`, `TELEGRAM_WEBHOOK_URL`, and
`TELEGRAM_WEBHOOK_SECRET`.

## Telegram

Send a URL for the best available media; use `/sd <URL>` for the lowest
available SD/lowest-resolution media.

| Command | Purpose |
|---|---|
| `/start`, `/help` | Start and usage help |
| `/status` | Account and quota status |
| `/link <code>`, `/unlink` | Manage DownAria account link |
| `/sd <URL>` | Request lower-quality media |
| `/showdesc` | Show/hide final result descriptions (default: hidden) |
| `/admin` | Allowlisted operator status only |

Result captions are hidden by default. `/showdesc` is a persistent
Telegram-user opt-in that shows descriptions under video, photo, gallery, and
MP3 deliveries. Send it again to hide them. `/hidequote` remains a
compatibility alias for the same toggle.

See [AGENTS.md](AGENTS.md) for the engineering contract and
[`docs/bot-breakdown.md`](docs/bot-breakdown.md) for full bot flow details.
