# Changelog

All notable changes to Fetchmoona will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [2.3.0] - 2026-04-30

### Fixed
- Wired the running backend to its existing DB-backed usage service so `/api/v1/*` now honors dynamic API-key enforcement, API-key validation, DB-loaded route limits, and request usage/event recording when the core backend schema is available.
- Restored the public `/api/v1/proxy` route so the live router, docs, and tests match the expected browser media-proxy contract again.
- Fixed secret-validation drift by updating config fixtures and examples to satisfy the current `WEB_SHARED_SECRET` minimum length requirement.
- Fixed runtime compile drift around optional Redis nonce/rate-limit helpers so the production server, tests, and build all agree on the current middleware contracts.

### Changed
- Updated backend docs, README, changelog notes, and agent guidance to match the actual runtime split: `/api/v1/web/*` always uses `X-DA-*` HMAC trust, `/api/v1/*` stays anonymous unless DB setting `fetchmoona.api_key_required` enables `X-API-Key`, and DB-backed features fail open when only bot tables are present.
- Re-enabled DB-backed route-limit loading and role resolution through the shared usage service in the production server wiring.
- Removed stale SQL migrations for DB-backed job persistence and kept the canonical shared schema aligned with the current file-based Fetchmoona job runtime.

### Tested
- Verified Fetchmoona with `go test ./...`, `go vet ./...`, and `go build ./cmd/fetchmoona`.

---

## [2.2.0] - 2026-04-28

### Added
- **Trusted web API surface** via `/api/v1/web/*` with HMAC validation headers from DownAria.
- **API key enforcement from database settings** using `public.system_config['fetchmoona.api_key_required']`.
- **Database-backed usage service** for API keys, usage events, daily stats, account lookup, and tier-aware rate limiting.
- **DB-backed route rate limiting** from `public.rate_limit_rules`, including seeded defaults for `public`, `user`, `premium`, and `premium_plus` tiers.
- **Admin-unlimited rate-limit behavior** by resolving account role/tier from `public.users` and bypassing limiter for admins.
- **Telegram bot integration groundwork** with shared `public.users`, `public.bot_sessions`, `public.referral_*`, and analytics tables.
- **Backend media proxy** (`/api/v1/proxy`) with Range request support for browser seeking, CORS support, and SSRF protection.
- **Liveness/readiness probes** at `/healthz/live` and `/healthz/ready` alongside richer `/health` diagnostics.
- **Async job cancellation** through `DELETE /api/v1/jobs/{id}`.
- **Stream profile enum** for clearer source capability detection.

### Changed
- Replaced env-hardcoded media/job HTTP limits with runtime DB rule loading and safe fail-open behavior when rule loading is unavailable.
- Route protection now distinguishes public API traffic, trusted web traffic, API key callers, logged-in users, premium tiers, and admins.
- Split runtime paths so ephemeral artifacts/jobs/downloads/merges use the OS temp root while persistent stats use user local app data.
- Documented `FETCHMOONA_TEMP_DIR` and `FETCHMOONA_STATS_DIR` as the supported runtime path overrides.
- Simplified extraction response handling around the flat JSON schema and stream profile metadata.
- Replaced the old `axel` download dependency with pure-Go download orchestration where applicable.
- Kept `/download` as the primary artifact doorway while `/jobs` remains the polling/artifact support surface.

### Improved
- Tier-aware limits now resolve from the API key owner or trusted web user instead of relying on a static caller role.
- Rate-limit reloads preserve token bucket state for unchanged rules and prefer role-specific/more-specific route matches.
- Direct media proxying and download flows better support browser playback and unstable signed source URLs.
- Health diagnostics cache expensive system checks to keep probes bounded.
- Request-scoped cookies are validated against destination hosts to avoid cross-host leakage.
- Startup logging and dependency readiness reporting provide clearer production diagnostics.

### Fixed
- Fixed shallow cookie destination validation and strengthened request-cookie host handling.
- Fixed missing graceful behavior when database-backed rate-limit loading fails; requests fail open rather than hard blocking traffic.
- Fixed route matching so prefix rules do not accidentally match unrelated sibling routes.
- Fixed auth/rate-limit identity selection so user/API-key/IP buckets are isolated correctly.

### Security
- Added HMAC web trust validation for frontend-to-backend calls.
- Added dynamic API key requirement control from DB settings.
- Hardened outbound proxy behavior with SSRF guard and redirect revalidation.
- Removed reliance on static env rate-limit knobs for production policy changes.

---

## [2.1.0] - 2026-04-11

### Added
- **Dual API Route Surface**
  - `/api/v1/*` and `/api/web/*` compatibility routes (historical)
- **Response Helpers**
  - Shared JSON response helpers and route wiring cleanup
- **Shared Response Helpers**
  - `internal/api/response.go` for consistent JSON responses
  - Eliminated code duplication between v1 and web routes
- **Build Tag Support**
  - Platform-specific code separation (`api_windows.go`, `api_unix.go`)
  - Clean Windows syscall handling
- **Version Flag**
  - `--version` flag to print version and exit
  - Version logged on server startup

### Changed
- **Code Organization**
  - Merged API routes from 4 files to 2 files (v1/routes.go + web/routes.go)
  - 50% reduction in file count while maintaining readability
- **Documentation**
  - Updated API and configuration references
  - Updated AGENTS.md with auth implementation details

### Improved
- Added smarter YouTube download behavior by preferring `yt-dlp` for YouTube/Googlevideo paths instead of wasting time on fragile direct saves first.
- Added fallback from direct media save failures into `yt-dlp` for unstable YouTube-like sources.
- Improved Instagram error taxonomy with stable platform-specific codes such as `instagram_auth_required`, `instagram_media_not_found`, and `instagram_rate_limited`.
- Changed runtime stats persistence away from temp storage so counters do not reset as easily on restarts.

### Fixed
- Windows build compatibility with proper syscall isolation
- Removed unused imports and duplicate code
- Fixed downloader failures where direct Googlevideo saves could stall or fail before a better downloader path was tried.
- Fixed spoofable bootstrap flow by requiring stricter server-side validation.

### Security
- Hardened request validation and session-related controls (historical).

### Technical Details
- **Test Coverage**: 13 tests (historical snapshot)
- **Build Status**: All tests passing
- **Breaking Changes**: None - fully backward compatible

### Notes
- Standalone mode available.

---

## [2.0.0] - Previous Release

Initial stable release with:
- Native-first extraction (Twitter/X, Instagram, Facebook, TikTok, Pixiv, Threads)
- Universal extraction via yt-dlp
- Smart download endpoint with sync/async support
- Merge and convert capabilities
- Async job system with artifact storage
- Health monitoring and dependency checks
- Unicode-safe filename handling
- SSRF protection and outbound validation
- Structured error model
- Pretty terminal logging
