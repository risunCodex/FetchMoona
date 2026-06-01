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

All optional. Server runs with zero config.

| Variable | Default | Description |
|----------|---------|-------------|
| `HOST` | `127.0.0.1` | Bind address (loopback only) |
| `PORT` | `8010` | Listen port |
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
| `INTERNAL_API_KEY` | (none) | API key for `/api/v1/cookies` endpoints. If unset, loopback-only access. |
| `API_KEY` | _(required)_ | Client API key for server-to-server auth. Must match frontend. Set via env only. Empty + empty HMAC = auth disabled. |
| `HMAC_SECRET` | _(required)_ | HMAC-SHA256 signing secret for server-to-server auth. Must match frontend. Set via env only. |
| `ALLOWED_ORIGIN` | (empty) | Strict CORS origin. Empty = wildcard `*` (dev). |
| `HMAC_MAX_AGE` | `5m` | Max age for HMAC request timestamps (anti-replay window). |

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
curl -X POST http://127.0.0.1:8010/api/v1/cookies \
  -H 'Content-Type: application/json' \
  -d '{"domain":"instagram.com","cookies":"sessionid=...; csrftoken=..."}'

# With API key (if INTERNAL_API_KEY is set):
curl -X POST http://127.0.0.1:8010/api/v1/cookies \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer your-secret-key' \
  -d '{"domain":"instagram.com","cookies":"sessionid=...; csrftoken=..."}'

# List (values hidden)
curl http://127.0.0.1:8010/api/v1/cookies

# Remove
curl -X DELETE http://127.0.0.1:8010/api/v1/cookies/<id>
```

Get cookies from browser DevTools → Application → Cookies:
- **Instagram**: `sessionid` + `csrftoken`
- **Facebook**: `c_user` + `xs`

## API Endpoints

### Public (client-facing)

| Method | Path | Purpose |
|--------|------|---------|
| `GET` | `/health` | Status, version, memory, uptime |
| `POST` | `/api/v1/extract` | Extract media from URL |
| `POST` | `/api/v1/download` | Start download task |
| `GET` | `/api/v1/download/{id}` | Task status |
| `DELETE` | `/api/v1/download/{id}` | Cancel download |
| `POST` | `/api/v1/merge` | Merge video + audio (requires ffmpeg) |
| `POST` | `/api/v1/convert` | Convert format (requires ffmpeg) |

### Internal (server management)

| Method | Path | Purpose |
|--------|------|---------|
| `POST` | `/api/v1/cookies` | Add cookie account |
| `GET` | `/api/v1/cookies` | List cookie accounts |
| `DELETE` | `/api/v1/cookies/{id}` | Remove cookie account |

## Development

```bash
go test ./...     # 17 packages
go vet ./...      # static analysis
gofmt -l .        # formatting check
```

See [AGENTS.md](AGENTS.md) for architecture and coding conventions.
