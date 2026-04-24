# Changelog

All notable changes to Fetchmoona will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [2.2.0] - 2026-04-25

### Added
- **Backend Media Proxy** (`/api/v1/proxy`, `/api/web/proxy`)
  - Supports **Range requests** for smooth media seeking in browsers
  - SSRF protection via outbound guard
  - CORS support for direct browser access
- **Stream Profile Enum**: Consolidated media type detection into a unified `stream_profile` field (`audio_only`, `muxed_progressive`, etc.)

### Changed
- **Simplified JSON Schema** (Breaking Change)
  - Flattened extraction response by removing nested `source` and `metadata` objects
  - Consolidated all metadata and source information directly under the `data` object
- **Downloader Engine**: Replaced `axel` with **`grab/v3`** (Pure Go)
  - Full support for **resumable downloads**
  - Better network recovery and progress reporting
  - Removed `axel` dependency from Docker image

### Improved
- **YouTube Playback**: Explicitly marked format 18 (360p) and 22 (720p) as muxed progressive streams to allow direct playback without merging
- **Logging**: Refined download stages (`Grab Download Start`, `Grab Download Complete`) for better visibility in server logs

---

## [2.1.0] - 2026-04-11

### Added
- **JWT Authentication** for web API integration
  - Session-based authentication for `/api/web/*` endpoints
  - Token creation via `POST /api/web/session`
  - Support for `Authorization: Bearer` header and `session` cookie
  - Configurable JWT secret, issuer, expiry, and client ID whitelist
- **Dual API Routes**
  - `/api/v1/*` - Legacy unauthenticated endpoints (backward compatible)
  - `/api/web/*` - JWT-authenticated endpoints for frontend integration
- **Authentication Infrastructure**
  - `internal/auth/` package with HMAC and JWT authenticators
  - HTTP middleware for JWT validation
  - Memory-based key and nonce stores
  - Replay attack prevention with nonce TTL
  - Constant-time signature comparison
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
  - Merged auth package from 6 files to 2 files (auth.go + middleware.go)
  - Merged API routes from 4 files to 2 files (v1/routes.go + web/routes.go)
  - 50% reduction in file count while maintaining readability
- **Configuration**
  - Added JWT configuration variables (JWT_SECRET, JWT_ISSUER, JWT_EXPIRY, WEB_CLIENT_IDS)
  - Auth configuration is optional for backward compatibility
- **Authentication Model**
  - `/api/v1/*` now uses API key-only protection when `API_KEYS_JSON` is configured
  - `/api/web/session` now requires a shared `WEB_BOOTSTRAP_SECRET` header before minting JWT web sessions
  - JWT web tokens are now additionally scoped by `sub=web-session`
- **Documentation**
  - Added comprehensive authentication guide (`docs/auth.md`)
  - Updated API reference with JWT session endpoint
  - Updated configuration reference with auth variables
  - Updated AGENTS.md with auth implementation details

### Improved
- Added smarter YouTube download behavior by preferring `yt-dlp` for YouTube/Googlevideo paths instead of wasting time on fragile direct saves first.
- Added fallback from direct media save failures into `yt-dlp` for unstable YouTube-like sources.
- Improved Instagram error taxonomy with stable platform-specific codes such as `instagram_auth_required`, `instagram_media_not_found`, and `instagram_rate_limited`.
- Changed runtime stats persistence to a local project runtime directory instead of temp storage so counters do not reset as easily on restarts.

### Fixed
- Windows build compatibility with proper syscall isolation
- Removed unused imports and duplicate code
- Fixed downloader failures where direct Googlevideo saves could stall or fail before a better downloader path was tried.
- Fixed spoofable web bootstrap flow by requiring a shared server-side bootstrap secret instead of trusting `client_id` alone.

### Security
- JWT HS256 signing with configurable secret
- Audience validation against client ID whitelist
- Issuer validation to prevent token reuse
- Subject validation for web-session JWT scope
- Token expiry validation (default 1 hour)
- HttpOnly cookie support for XSS protection
- Shared bootstrap secret required for `/api/web/session`

### Technical Details
- **Test Coverage**: 13 tests (11 auth unit tests + 2 integration tests)
- **Build Status**: All tests passing
- **Breaking Changes**: None - fully backward compatible
- **Dependencies**: Added `github.com/golang-jwt/jwt/v5`

### Notes
- Standalone mode available when JWT config is not provided
- `/api/v1/*` endpoints remain public unless `API_KEYS_JSON` is configured
- `/api/web/*` endpoints require JWT when auth is configured
- `/api/web/session` is now intended only for the DownAria server bridge and must present `X-Web-Key`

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
