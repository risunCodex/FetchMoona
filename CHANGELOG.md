# Changelog

## v3.0.0 — 2026-05-31

### Features

- **7 native platform extractors** — Twitter/X, Facebook, Instagram, TikTok, Threads, Pixiv, Pinterest
- **yt-dlp universal extraction** — catch-all for 1000+ platforms (YouTube, Reddit, Vimeo, Dailymotion, SoundCloud, etc.)
- **Full Chrome HTTP/2 fingerprint** — `bogdanfinn/tls-client` with Chrome_146/Firefox_147 profiles, passes Akamai + Cloudflare
- **Chunked download engine** — auto-escalating concurrency 4→12 workers, server-wide cap (default 6)
- **Auto-merge** — `audio_url` field triggers parallel video+audio download → ffmpeg merge → mp4
- **Audio convert** — `audio_only: true, format: "mp3"` → download → ffmpeg extract → target format
- **SSE progress streaming** — real-time download progress via `/api/v1/download/{id}/progress`
- **Cookie pool** — multi-account rotation for Instagram/Facebook, auto-detects JSON/Netscape/raw format
- **Smart probe** — GET `Range: bytes=0-0` (no HEAD, more reliable across CDNs)
- **CJK/Unicode filenames** — blacklist approach preserves all Unicode, only blocks dangerous chars
- **Skip-if-exists** — same filename + same size → instant complete (resume feature)
- **CDN header auto-detect** — `headersForURL()` maps domain → required Referer per platform
- **ASCII startup banner** — FetchMoona art + init steps (TLS Client, Extractors, yt-dlp, etc.)
- **Scripts** — `scripts/fetch.ps1` (extract + auto-download), `scripts/download.ps1` (direct download with progress)

### Security Hardening (v3.0.0-security)

64 issues identified via deep scan, all remediated:

#### CRITICAL fixes
- **SSRF redirect validation** — each redirect hop validated via `security.ValidateURL` (prevents open-redirect SSRF)
- **Rate limiter fail-closed** — no longer allows all traffic when IP tracking exceeds 100k entries
- **XFF spoofing eliminated** — rate limiter uses `RemoteAddr` only, ignores `X-Forwarded-For`
- **yt-dlp URL scheme whitelist** — only `http://` and `https://` allowed (blocks `file://`, `data:`)

#### HIGH fixes
- **`audio_url` SSRF validation** — same `security.ValidateURL` check as primary URL
- **ffmpeg path injection blocked** — rejects protocol prefixes (`concat:`, `http://`, `pipe:`, etc.)
- **Twitter guest token thundering herd** — single-lock refresh prevents concurrent token storms
- **yt-dlp stdout memory bomb** — `io.LimitReader` on pipe (8MB cap during read, not after)
- **yt-dlp zombie processes (Windows)** — process group creation for clean tree kill
- **Cookie domain matching** — RFC 6265 compliant (was `HasSuffix` which matched `.com` to all `.com` domains)
- **`GetByID` race condition** — returns copy instead of internal pointer
- **`NewClient` panic removed** — returns error instead of crashing server
- **Internal endpoints auth** — `/api/v1/cookies` restricted to loopback or `INTERNAL_API_KEY`
- **Error messages sanitized** — internal errors logged server-side, generic message to client
- **Output path disclosure** — responses return `filepath.Base()` only

#### MEDIUM fixes
- SSE progress timeout (10 min max connection)
- Subscriber cap (10 per task, prevents memory exhaustion)
- Cache data race fix (copy under lock)
- Cache LRU memory compaction
- Download size limit (2GB cap via `io.LimitReader`)
- Chunk file `Sync()` before close (crash safety)
- `assembleChunks` size verification (detects corruption)
- Concurrency escalator dedup (prevents over-escalation)
- `filenameFromURL` sanitization
- UTF-8 safe filename truncation (never splits multi-byte chars)
- `WithTimeout` actually wired (was no-op)
- `workspace.SetRoot` atomic (test race fix)
- `List()` deep-copies Cookie slice
- `-movflags +faststart` only for MP4/MOV
- Facebook regex bounded (`[^}]{0,500}`)
- TikTok URL scheme validation (http/https only, SSRF at download layer)
- Threads ReDoS mitigation (`{1,1000}` cap)
- Threads engagement locale expanded
- `parseHumanInt` dot handling fixed
- Pinterest `CanHandle` proper host check
- yt-dlp cookie file deferred cleanup

#### LOW fixes
- Dead code removed (unused regexes, `hostPattern`, duplicate Pixiv regexes)
- GraphQL fallback logged at DEBUG
- FxTwitter regex backtracking reduced
- Pinterest sort → `sort.Slice`
- `BinaryPath` returns empty on not-found
- Cookie truncation at boundary
- Request ID sanitized (max 64 chars, alphanumeric)
- Rate limiter cleanup goroutine lifecycle
- `WriteJSON` error logged
- Config range validation with clamping
- `DOWNLOAD_CONCURRENCY` capped at 64

### Architecture

- `internal/platform/ytdlp/` — command, decode, errors, proc_windows/proc_other
- `internal/api/middleware.go` — `internalOnly`, `sanitizeRequestID`, fail-closed rate limiter
- `internal/httpx/client.go` — redirect validation loop, `WithTimeout` wired
- `internal/ffmpeg/` — `validatePath()` helper
- `internal/workspace/` — `atomic.Value` for root, `MinimalEnv` includes Windows home dirs

### Breaking Changes

- Cookie endpoints now require loopback access or `INTERNAL_API_KEY` (was open)
- Rate limiter uses `RemoteAddr` only (XFF ignored — if behind reverse proxy, configure proxy to set RemoteAddr)
- `DOWNLOAD_CONCURRENCY` capped at 64 (previously unbounded)
- Merge/convert responses return filename only (was full server path)
- Internal errors no longer leaked to client responses

### Configuration

New env vars:
- `INTERNAL_API_KEY` — Bearer token for cookie management endpoints

Changed defaults:
- Rate limiter: fail-closed on capacity overflow (was fail-open)
- Config validation: values clamped to safe ranges with warnings
