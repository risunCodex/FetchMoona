# Changelog

All notable changes to Fetchmoona will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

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
- **Documentation**
  - Added comprehensive authentication guide (`docs/auth.md`)
  - Updated API reference with JWT session endpoint
  - Updated configuration reference with auth variables
  - Updated AGENTS.md with auth implementation details

### Fixed
- Windows build compatibility with proper syscall isolation
- Removed unused imports and duplicate code

### Security
- JWT HS256 signing with configurable secret
- Audience validation against client ID whitelist
- Issuer validation to prevent token reuse
- Token expiry validation (default 1 hour)
- HttpOnly cookie support for XSS protection
- Replay attack prevention via nonce store (HMAC, not exposed)
- Timestamp validation for request freshness (HMAC, not exposed)

### Technical Details
- **Test Coverage**: 13 tests (11 auth unit tests + 2 integration tests)
- **Build Status**: All tests passing
- **Breaking Changes**: None - fully backward compatible
- **Dependencies**: Added `github.com/golang-jwt/jwt/v5`

### Notes
- HMAC authentication code exists but is not exposed in configuration
- Standalone mode available when JWT config is not provided
- `/api/v1/*` endpoints remain unauthenticated for backward compatibility
- `/api/web/*` endpoints require JWT when auth is configured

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
