# AGENTS.md — FetchMoona-go v3

Media extraction and download backend for DownAria. Local REST API with 7 native
platform extractors + yt-dlp universal fallback, full Chrome HTTP/2 fingerprinting
via bogdanfinn/tls-client, hardened against SSRF/injection/DoS.

## Stack

- Go 1.24+, `net/http` (Go 1.22+ routing, no framework)
- `log/slog` structured logging (`tint` pretty / JSON)
- `bogdanfinn/tls-client` — full Chrome/Firefox fingerprint (TLS + HTTP/2 SETTINGS + ALPN/ALPS)
- Profiles: Chrome_146, Firefox_147 (Cloudflare-bypass verified)
- Core deps: godotenv, uuid, tls-client, tint, testify

## Commands

```sh
# Build
go build ./cmd/fetchmoona

# Run (loads .env then serves)
go run ./cmd/fetchmoona

# Tests
go test ./...

# Verify
go vet ./...
gofmt -l .
```

## Architecture

```
cmd/fetchmoona/main.go         wiring: workspace → cache → registry → engine → server
internal/
  api/                         router, middleware, handlers:
                                 extract, download, merge, convert, cookies, health
  cache/                       in-memory LRU cache with TTL for extract results
  config/                      env-driven Config with defaults
  download/                    chunked downloader: task, retry, progress, chunk, resume, engine
  extract/                     Result/MediaItem types, Extractor interface, Registry, ParseRegexInt64
  ffmpeg/                      merge, convert, verify (ffprobe), cross-platform exec
  httpx/                       tls-client fluent HTTP (Chrome_146/Firefox_147 h2)
    cookie/                    cookie parser (JSON/Netscape/raw) + multi-account pool
  media/                       shared utilities: format, quality, filename, probe, strings
  platform/                    one package per platform extractor
    twitter/ facebook/ instagram/ tiktok/ threads/ pixiv/ pinterest/
    ytdlp/                     universal catch-all via yt-dlp subprocess (command, decode, errors)
  security/                    SSRF validation, safe paths, safe filenames, URL redaction
  workspace/                   temp dir lifecycle, cleanup, MinimalEnv for subprocesses
```

### Request flow

1. `api` handler validates input → `security.ValidateURL`
2. Cache check (hit → return immediately)
3. `extract.Registry.Detect` picks the first extractor whose `CanHandle` matches
   (native extractors first; yt-dlp is the catch-all, registered last)
4. Native: `httpx.Client` (tls-client h2) fetch + parse. yt-dlp: subprocess `--dump-single-json`
5. `enrichMedia()` runs parallel `media.Probe` for file sizes + generates filenames
6. Result cached, returned to client
7. Downloads (auto-routed by request fields):
   - normal: `media.Probe` → chunk plan → concurrent goroutines → assemble → atomic rename
   - `audio_url` set: download video + audio parallel (chunked) → `ffmpeg.Merge` → mp4
   - `audio_only` + `format`: download source → `ffmpeg.Convert` → mp3/m4a/aac
8. Merge/Convert endpoints: download pair → `ffmpeg.Merge`/`Convert` → verify → return

## Extractor contract

```go
Platform() string
CanHandle(url string) bool
Extract(ctx context.Context, url string) (*extract.Result, error)
```

Constructor: `NewExtractor(client *httpx.Client, pool *cookie.Pool)`.

## Platform strategies

Native extractors own specific URL patterns (checked first, in order). Any URL
not claimed by a native extractor falls through to yt-dlp (catch-all, registered
last). There is **no fallback** — if a native extractor claims a URL, it handles
it exclusively. yt-dlp NEVER touches URLs that native extractors match.

| Platform  | Strategy                                          | Cookies | Profile |
|-----------|---------------------------------------------------|---------|---------|
| Twitter/X | GraphQL guest token → FxTwitter NSFW fallback     | auto    | native  |
| Facebook  | HTML scrape, public → cookie fallback, multi-regex author | yes | native |
| Instagram | GraphQL GET + Internal API mobile fallback         | yes     | native  |
| TikTok    | tikwm.com API                                     | no      | native  |
| Threads   | Multi-profile fetch + scoring + engagement parse  | no      | native  |
| Pixiv     | AJAX API (`/ajax/illust/{id}` + `/pages`)         | no      | native  |
| Pinterest | originals/ scan + v1.pinimg.com video detection   | no      | native  |
| *(others)* | yt-dlp subprocess (`--dump-single-json`)          | pool    | external |

`Result.ExtractProfile` differentiates the source: `risuncode.native` (set by
registry when empty) vs `external.dlp` (set explicitly by the yt-dlp extractor).

## API endpoints

All responses: `{"ok": bool, "data": {...}, "error": "code", "message": "...", "response_time_ms": N}`

### Public (client-facing)

| Method | Path                              | Purpose                        |
|--------|-----------------------------------|--------------------------------|
| GET    | /health                           | status, version, memory, uptime |
| POST   | /api/v1/extract                   | `{url}` → media result (cached) |
| POST   | /api/v1/download                  | `{url, filename?, author?, title?}` → task id |
| GET    | /api/v1/download/{id}             | task status                    |
| GET    | /api/v1/download/{id}/progress    | SSE progress events            |
| DELETE | /api/v1/download/{id}             | cancel + cleanup               |
| POST   | /api/v1/merge                     | `{video_url, audio_url, format?}` → output |
| POST   | /api/v1/convert                   | `{url, format, audio_only?}` → output |

### Internal (server management)

| Method | Path                              | Purpose                        |
|--------|-----------------------------------|--------------------------------|
| POST   | /api/v1/cookies                   | `{domain, cookies}`            |
| GET    | /api/v1/cookies                   | list accounts + health         |
| DELETE | /api/v1/cookies/{id}              | remove account                 |

## Shared utility packages

All platform extractors MUST use these shared helpers. Do NOT create per-package
copies of string/URL/quality utilities.

| Package | Key exports | Purpose |
|---------|-------------|---------|
| `media` | `ExtFromURL`, `ExtOrDefault`, `QualityLabel`, `QualityFromURL` | Extension + quality detection |
| `media` | `UnescapeJSON`, `HTMLUnescape`, `Dedupe`, `DedupeStrings` | String utilities (shared across all platforms) |
| `media` | `BuildFilename`, `SafeFilename`, `Probe`, `WithReferer` | Filename gen, remote probe with options |
| `extract` | `ParseRegexInt64`, `Int64Ptr` | Engagement parsing helper |
| `security` | `ValidateURL`, `SafeFilename`, `SafePath`, `RedactURL` | Single source of truth for validation |
| `workspace` | `Root`, `Dir`, `Ensure`, `Cleanup`, `MinimalEnv` | Temp dir lifecycle |
| `ffmpeg` | `Merge`, `Convert`, `Verify`, `Run`, `Available` | FFmpeg operations |
| `cache` | `New`, `Key`, `Get`, `Set`, `Evict` | Extract result caching |

## Conventions

- Files stay under ~300 lines; split by concern
- Error messages: `"package: what happened, actionable context"`
- No nil errors — always return descriptive error or valid result
- **Never expose internal errors to clients** — log detailed error, return generic message
- `httpx.WithAllowPrivate()` is **test-only**
- Downloader stale timeout is **idle-based** (no bytes for N seconds)
- Download concurrency **auto-escalates** from 4→12 workers per task (IDM-style ramp-up)
- Server-wide download cap: `MAX_CONCURRENT_DOWNLOADS=6` (tuned for 300Mbps; queues beyond cap)
- Config values are **range-clamped** (concurrency 1–64, RPM 0–1000, etc.)
- CDN headers auto-detected per platform URL (`headersForURL` in `api/download.go`)
- Content type for Facebook detected from **original URL** (redirects strip markers)
- Engagement counts use `*int64` (absent ≠ zero); use `extract.ParseRegexInt64` for parsing
- Filenames: `author_title_hash_[DownAria.vercel.app].ext` via `media.BuildFilename`
- ContentType vocabulary: `"video"`, `"image"`, `"carousel"` (multi-item), `"reel"`, `"story"`, `"post"`, `"ugoira"`
- Quality labels: video → `"1080p"`, `"720p"` etc via `media.QualityLabel`; image → `"1920x1080"` or `"original"`
- Thumbnail: lightweight preview URL (not original); Pixiv uses `regular` (master1200)
- **No per-package wrappers** — call `media.*` / `extract.*` / `security.*` directly
- Logging: only lifecycle events at INFO; outgoing HTTP only logged on error (WRN); poll requests silenced
- **SSRF validation on ALL user-supplied URLs** — including `audio_url`, redirect targets, tikwm responses
- **ffmpeg paths validated** — reject protocol prefixes (`concat:`, `http://`, `pipe:`, etc.)
- **Internal endpoints** (`/api/v1/cookies`) require loopback or `INTERNAL_API_KEY`

## Known Limitations & Workarounds

### Pixiv CDN blocks HEAD requests
Some Pixiv CDN nodes return a 146-byte error page for HEAD. The probe uses
`GET Range: bytes=0-0` as fallback, parsing `Content-Range` for total size.
Configured via `media.WithReferer("https://www.pixiv.net/")`.

### Facebook CDN URLs expire (~30 min)
The `oe` query param is a hex Unix timestamp. Cached results may contain expired
URLs. Client should re-extract if download fails with 403.

### Facebook sensitive/stories content
Requires cookie (`c_user` + `xs`). Without auth, extractor returns
`auth_required` error. No free "tikwm for Facebook" alternative exists.

### Instagram rate limiting
GraphQL public endpoint rate-limits aggressively. Fallback chain:
1. GraphQL public (no cookie)
2. GraphQL with cookie from pool
3. Internal API mobile endpoint with cookie + CSRF token

### Twitter guest token rotation
Guest tokens expire after ~3 hours. The `graphql.go` token manager auto-refreshes.
Bearer token is configurable via `TWITTER_BEARER_TOKEN` env var.

### yt-dlp is a separate subprocess (own HTTP stack)
yt-dlp does NOT use `bogdanfinn/tls-client` — it's a Python subprocess with its
own networking. Our Chrome fingerprint only applies to native extractors and the
Go download engine. For sites requiring browser impersonation (Dailymotion, etc.),
yt-dlp uses `curl_cffi`, which must be installed separately.

**curl_cffi version constraint:** yt-dlp only supports curl_cffi `0.5.10` and
`0.10.x`–`0.14.x`. `pip install curl_cffi` defaults to the latest (e.g. 0.15.0)
which yt-dlp reports as "unsupported" and silently disables impersonation. Pin it:
```sh
pip install "curl_cffi>=0.10,<0.15"
yt-dlp --list-impersonate-targets   # verify targets appear
```

### yt-dlp format filtering
`decode.go` skips stream protocols (`m3u8`, `dash`, etc. — not directly
downloadable). Video-only DASH formats (YouTube 1080p+) are paired with the best
audio via `AudioURL` + `NeedsMerge: true`. Merge output is always mp4 regardless
of source container. yt-dlp CDN URLs (googlevideo, dmcdn) are signed — no Referer
needed for download.

### Port 8080 blocked on Windows
Some Windows machines have port 8080 occupied. Use `PORT=9090` env override.

### PowerShell 5.1 Unicode display
Terminal shows `?` for CJK/emoji. The actual UTF-8 content is correct.
Fix: `[Console]::OutputEncoding = [System.Text.Encoding]::UTF8`

### TLS fingerprint detection
`bogdanfinn/tls-client` provides full Chrome_146 h2 fingerprint including:
- TLS ClientHello (cipher suites, extensions, curves)
- HTTP/2 SETTINGS frame (header table size, max concurrent streams, window size)
- ALPN/ALPS negotiation
- Header order and pseudo-header priority

This passes Akamai fingerprint checks and Cloudflare bot detection.
Using raw `net/http` or `refraction-networking/utls` with h1.1 creates
ALPN/ALPS contradictions that trigger Cloudflare challenges.

### SSRF protection
All outgoing requests pass through `security.ValidateURL` which blocks:
- Private/loopback/link-local IPs
- CGNAT range (100.64.0.0/10)
- Cloud metadata endpoints (169.254.169.254)
- `.local` / `.internal` suffixes
- DNS resolution to private IPs

`httpx.WithAllowPrivate()` bypasses this for **tests only**.

## Security

- TLS: full Chrome h2 fingerprint (Akamai-verified, Cloudflare-bypass proven)
- SSRF: unified validation in `security.ValidateURL`, enforced in `httpx.Client`
  - Redirect validation: each hop validated (prevents open-redirect SSRF)
  - DNS rebinding mitigation: redirect targets re-validated
  - `audio_url` field validated same as primary URL
  - ffmpeg paths reject protocol prefixes (prevents `concat:`, `http://` injection)
- Paths: `security.SafePath` + `security.SafeFilename` validate all output paths
  - UTF-8 safe truncation (never splits multi-byte characters)
  - `filenameFromURL` output sanitized before use
- Logs: `security.RedactURL` redacts sensitive query params (token, key, secret)
- No `InsecureSkipVerify` — all TLS certificates validated
- Body limit middleware on all routes
- Per-IP sliding-window rate limiting (uses `RemoteAddr` only, ignores XFF)
  - Fails closed when IP tracking exceeds capacity (100k IPs)
- Cookie values never exposed in list endpoint responses
- Internal endpoints (`/api/v1/cookies`) restricted:
  - Default: loopback-only (127.0.0.1, ::1)
  - With `INTERNAL_API_KEY`: Bearer token auth from any source
- Request IDs sanitized (alphanumeric + dashes, max 64 chars)
- SSE connections capped at 10 min duration, 10 subscribers per task
- Download chunks verified on assembly (size mismatch = error, not silent corruption)
- yt-dlp subprocess: URL scheme whitelist (http/https only), stdout capped, process group kill

## Testing

```sh
go test ./...                              # all 17 packages
go test ./internal/media/ -v               # utility tests
go test ./internal/platform/twitter/ -v    # single platform
LIVE_FP=1 go test ./internal/httpx/ -v     # fingerprint echo (network)
LIVE_SO=1 go test ./internal/httpx/ -v     # Cloudflare bypass (network)
LIVE_ALL=1 go test ./internal/httpx/ -v    # all profiles vs CF (network)
```
