# Fetchmoona Agent Guide

This file is for coding agents working in this repository.
It captures the project's build/test commands, API intent, and coding style.

## Project Summary

- Fetchmoona is a Go service for extracting media metadata and producing downloadable artifacts.
- Primary client flow is `extract -> download`.
- `/api/v1/download` is the main artifact endpoint.
- `/api/v1/download` may return either:
  - `200` with a streamed file, or
  - `202` with async job metadata to poll.
- `/api/v1/jobs` is a support endpoint for polling/artifact retrieval, not the normal first step for clients.

## Repo Layout

- `cmd/fetchmoona/` - process entrypoint and wiring.
- `internal/api/` - HTTP handlers, envelopes, validation, health, async job routing.
- `internal/auth/` - HMAC and JWT authentication, middleware, key/nonce stores.
- `internal/extract/` - shared extract pipeline, normalization, filename generation, cache.
- `internal/media/` - download, select, merge, convert orchestration.
- `internal/outbound/` - SSRF guard and outbound HTTP client behavior.
- `internal/platform/` - native and generic extractor integrations.
- `internal/storage/` - jobs and artifact persistence.
- `internal/runtime/` - unified runtime/temp root helpers and process environment helpers.
- `docs/` - API, models, examples, errors, config, authentication.

## External Rule Files

- No `.cursor/rules/`, `.cursorrules`, or `.github/copilot-instructions.md` files are present in this repo at the time of writing.
- If one is added later, treat it as higher priority than this file.

## Build Commands

- Run the service:
  - `go run ./cmd/fetchmoona`
- Build the binary:
  - `go build -o fetchmoona.exe ./cmd/fetchmoona`
- Build without specifying output name:
  - `go build ./cmd/fetchmoona`

## Test Commands

- Run all tests:
  - `go test ./...`
- Run one package:
  - `go test ./internal/api`
  - `go test ./internal/media`
- Run one named test in one package:
  - `go test ./internal/api -run TestDownloadEndpointUsesConvertForHLSAudioSource`
  - `go test ./internal/media -run TestSelectPrefersSeparateMP4AndM4A`
- Run tests verbosely:
  - `go test -v ./...`
- Re-run a package without test cache:
  - `go test -count=1 ./internal/api`

## Formatting And Tooling

- Format Go files with:
  - `gofmt -w <files>`
- The codebase relies on standard Go formatting rather than custom formatting rules.
- There is no dedicated lint configuration checked in right now; use idiomatic Go and keep code `gofmt`-clean.

## Core Product Rules

- Preserve native-first extraction ownership.
  - Native extractors win for owned platforms.
  - Generic `yt-dlp` is fallback/universal, not the first choice when a native extractor applies.
- Keep source-page orchestration on the shared extract pipeline.
  - `/extract`, `/download`, `/merge`, and async download jobs should not drift into separate extraction behavior.
- Keep `/download` as the main artifact doorway.
  - It may resolve to direct download, merge, convert, or async follow-up.
- Keep `/jobs` as secondary support.
- Keep runtime files under the unified runtime root, not scattered temp directories.

## API Contract Rules

- Public JSON envelopes should stay consistent:
  - success: `success`, `response_time_ms`, `data`
  - error: `success`, `response_time_ms`, `error`
- Preserve public fields unless there is a deliberate contract change:
  - `extract_profile`
  - `filename`
  - stable error `kind` / `code`
- `X-Fetchmoona-Mode` is diagnostic metadata, not the main public contract.
- If `/download` returns `202`, clients are expected to follow returned job URLs.
- Request-scoped cookies are accepted for any valid request host by default.

## Authentication

Fetchmoona has dual authentication implementation:

### HMAC-SHA256 (Public API - `/api/v1/*`)
- Enabled when `API_KEYS_JSON` is configured
- Supports: API key/secret pairs, nonce-based replay prevention, timestamp validation
- Signature: `HMAC-SHA256(METHOD\nPATH\nTIMESTAMP\nNONCE\nBODY_HASH, secret)`
- `/api/v1/*` stays public only when HMAC config is absent

### JWT HS256 (Web API - `/api/web/*`)
- Active and documented for DownAria frontend integration
- Session creation: `POST /api/web/session` with `client_id`
- Token delivery: `Authorization: Bearer <token>` or `session` cookie (HttpOnly)
- Claims: issuer=`fetchmoona`, audience=client_id, expiry=1h
- Whitelist-based client ID validation

### Configuration
- JWT secret: `JWT_SECRET`
- JWT issuer: `JWT_ISSUER` (default: `fetchmoona`)
- JWT expiry: `JWT_EXPIRY` (default: `1h`)
- Web client IDs: `WEB_CLIENT_IDS` (comma-separated)

### Standalone Mode
- If JWT config is not provided, only `/api/v1/*` endpoints are available
- `/api/web/*` endpoints require JWT configuration
- Auth is optional for backward compatibility, but invalid partial auth config should fail clearly

## Code Style

- Follow idiomatic Go.
- Prefer small, ownership-based packages under `internal/`.
- Reuse existing helpers before adding new abstractions.
- Avoid duplicating orchestration across sync and async paths.
- Prefer explicit control flow over clever abstractions.
- Keep exported APIs minimal.
- Keep structs and field names clear and stable.
- Use `camelCase` for private identifiers and `PascalCase` for exported ones.
- Prefer descriptive names over shortened ones unless the abbreviation is standard Go (`ctx`, `req`, `err`).

## Imports

- Use standard Go import grouping as produced by `gofmt`.
- Keep standard library imports first, then internal module imports.
- Do not manually align or sort imports beyond what `gofmt` does.

## Types And Data Modeling

- Prefer concrete structs for API/data models.
- Use interfaces for service boundaries and pluggable behaviors only where already consistent with the package.
- Keep request/response structs explicit and JSON-tagged.
- Preserve stable JSON field names and avoid renaming public fields casually.

## Error Handling

- Prefer the structured app error model from `internal/extract`.
- Use stable `kind`/`code` pairs.
- Return safe client-facing messages.
- Preserve retryability semantics where applicable.
- Do not introduce ad-hoc error strings for public HTTP behavior when an existing code/kind fits.
- If you add a new public error code, update docs and tests.

## Correctness Priorities

- Prefer correctness over site-specific shortcuts.
- Avoid hardcoding platform names if a source-trait heuristic can solve the problem.
- Treat signed and hot URLs as ephemeral.
- Respect SSRF guard and outbound validation.
- Preflight direct media where appropriate.
- Propagate `Referer` and `Origin` when anti-hotlink behavior requires them.
- Do not leak cookies across host boundaries.
- Do not reintroduce cookie platform or host allowlists unless product requirements explicitly change.
- Do not reintroduce platform-specific outbound host allowlists unless product requirements explicitly change.
- Defer `ffmpeg`/merge requirements until the selected mode actually needs them.
- Validate merged/converted outputs with `ffprobe` where applicable.

## Filenames And Unicode

- Preserve Unicode scripts in metadata and safe filenames.
- Keep filename sanitization deterministic.
- Preserve Windows reserved-name protections.
- Do not regress ASCII fallback behavior for `Content-Disposition`.

## Testing Expectations

- Add or update tests whenever touching:
  - extraction
  - selection
  - download
  - merge
  - convert
  - async orchestration
  - filename behavior
  - error taxonomy
- Prefer regression tests for real bugs already seen:
  - HLS handling
  - hot/signed URL expiry
  - selector mismatches
  - cookie/header propagation
  - async parity
  - Windows filename edge cases
- After substantial changes, run `go test ./...`.

## Docs Expectations

- Update docs when changing public API behavior, response fields, error codes, or primary flow guidance.
- Keep `docs/api.md`, `docs/errors.md`, `docs/models.md`, `docs/examples.md`, and `README.md` aligned.

## Do / Don't

- Do preserve native-first behavior.
- Do preserve smart `/download` behavior across sync and async flows.
- Do keep runtime/temp handling centralized.
- Don't bypass the shared extract pipeline for source-page workflows.
- Don't add platform-specific hacks when a generic heuristic can solve the issue.
- Don't introduce a new public field or error code without updating docs and tests.
