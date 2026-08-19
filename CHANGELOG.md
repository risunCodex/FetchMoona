# CHANGELOG — FetchMoona-go

## 2026-08-19 — Full-stack enhancement + codebase restructure

### New features

- **Versioned database migrations** with advisory lock, checksum verification, and6 total migrations
- **Revocable account session authority** (session_version + security_changed_at)
- **JWT keyring** with active/previous key rotation and session claim binding
- **HMAC keyring** with kid-aware signing, rotation, and startup validation
- **HTTP ingress hardening**: strict JSON decoder, generic rate limiting, SSRF policy, CORS exact-origin
- **Task + artifact principal binding** with privacy-safe fingerprints
- **Persistent idempotent task starts** with hash-only storage (no raw body/URL)
- **Event-driven task progress** via TaskSubscriberHub (SSE + polling fallback)
- **Extraction pipeline**: provider executor, singleflight billing, circuit breaker, bounded concurrency
- **Ordered shutdown** (cancel tasks → close subscribers → flush coalescers → cleanup → close deps)
- **Disk-pressure admission** with projected size + guest/authenticated floors + typed terminal status
- **UTC calendar-day quota** resetting at00:00 UTC
- **Signed HMAC keyset cursors** for all list endpoints
- **Batch retention cleanup** for telemetry, audit, guest usage, idempotency, Telegram updates
- **PostgreSQL pool tuning** (MaxConns, MinConns, MaxConnLifetime, MaxConnIdleTime, HealthCheckPeriod)
- **API-key read-only lookup** (no per-request PostgreSQL write)
- **Bounded API-key last-seen coalescer** with periodic batch flush
- **Telegram**: durable update reservations, bounded gallery, progress coalescing, retry with backoff
- **Container**: pinned inputs, checksum verification, non-root user, HEALTHCHECK
- **Verification gates**: fuzz targets, provider fixtures, engine lifecycle benchmarks

### Codebase restructure

Merged/split files for clearer ownership:

| Before | After | Rationale |
|---|---|---|
| `accounts/accounts.go` (894 lines) | `types.go` + `store.go` | Split domain types from persistence |
| `accounts/{keys,key_coalescer}.go` | `apikeys.go` | Same owner, one file |
| `accounts/{integrations,telegram_updates}.go` | `telegram.go` | All Telegram integration in one place |
| `accounts/{usage,idempotency}.go` | `quota.go` | Usage + idempotency = quota lifecycle |
| `accounts/{cursor,migration}.go` | `store.go` | Store infrastructure |
| `engine/engine.go` (1816 lines) | extracted `tracker.go` | ProgressTracker + subscriber hub |
| `engine/{artifact,leases,limits}.go` | `artifact.go` | All artifact lifecycle |
| `telegram/{progress,retry,message_format}.go` | `helpers.go` | Three tiny files → one |
| `telegram/state.go` | `adapter.go` | Rename: it's the domain adapter |
| `telegram/telegram.go` | `transport.go` | Rename: it's the runtime |
| `transport/http/{auth_limits,ingress_hardening}.go` | `auth.go` | Same concern: request auth |

Production file count:59 →47 (-12 files).

### Verification

- `go test ./...`:16/16 packages PASS
- `go vet ./...`: clean
- DownAria-nx `npm run verify:baseline`: PASS
