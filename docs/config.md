# Configuration And Operations

## Environment Variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `ADDR` | `:8080` | HTTP listen address |
| `HTTP_READ_TIMEOUT` | `15s` | server read timeout |
| `HTTP_WRITE_TIMEOUT` | `5m` | server write timeout |
| `HTTP_IDLE_TIMEOUT` | `60s` | server idle timeout |
| `EXTRACT_TIMEOUT` | `30s` | outbound extraction timeout |
| `EXTRACT_CACHE_TTL` | `10m` | extraction cache TTL |
| `EXTRACT_CACHE_DIR` | temp-dir based | extraction cache location |
| `ARTIFACT_TTL` | `30m` | artifact retention TTL |
| `ARTIFACT_DIR` | temp-dir based | artifact store location |
| `ARTIFACT_MAX_BYTES` | `2147483648` | max total artifact storage before oldest cleanup |
| `JOB_DIR` | temp-dir based | job manifest location |
| `MAX_DOWNLOAD_BYTES` | `536870912` | max downloaded artifact size |
| `MAX_OUTPUT_BYTES` | `536870912` | max sync/merge/convert output size |
| `MAX_MEDIA_DURATION` | `2h` | max accepted media duration |
| `YTDLP_BINARY` | `yt-dlp` | path or binary name for `yt-dlp` |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `LOG_FORMAT` | `json` | `json`, `text`, `pretty`, or `auto` |
| `OUTBOUND_BLOCKED_CIDRS` | built-in list | extra blocked ranges for outbound security |
| `JWT_SECRET` | _(empty)_ | JWT signing secret for web API authentication (optional) |
| `WEB_BOOTSTRAP_SECRET` | _(empty)_ | Shared secret required to mint `/api/web/session` tokens |
| `WEB_SESSION_RATE_LIMIT` | `20` | max `/api/web/session` requests per IP within the configured window |
| `WEB_SESSION_RATE_WINDOW` | `1m` | rate limit window for `/api/web/session` |
| `JWT_ISSUER` | `fetchmoona` | JWT issuer claim |
| `JWT_EXPIRY` | `15m` | JWT token expiration duration |
| `WEB_CLIENT_IDS` | _(empty)_ | Comma-separated list of allowed JWT client IDs |
| `API_KEYS_JSON` | _(empty)_ | JSON array of API key records for protected `/api/v1/*` mode |
| `NONCE_TTL` | `5m` | nonce retention for HMAC replay protection primitives |
| `TIMESTAMP_MAX_AGE` | `5m` | max accepted HMAC timestamp skew |

## Authentication Modes

- no auth config: `/api/v1/*` stays public and `/api/web/*` is unavailable
- `JWT_SECRET` + `WEB_CLIENT_IDS` + `WEB_BOOTSTRAP_SECRET`: `/api/web/session` requires `X-Web-Key` and the rest of `/api/web/*` is JWT-protected
- `API_KEYS_JSON`: `/api/v1/*` is API-key protected (`X-API-Key`)
- both JWT and API key config: both protected surfaces are enabled at the same time
- partial invalid auth config fails startup instead of silently changing router behavior

## Dependency Matrix

| Dependency | Purpose | Fallback / Impact |
| --- | --- | --- |
| `yt-dlp` | universal extraction and source-page download/selection | source-page merge/extraction unavailable without it |
| `ffmpeg` | convert and merge pipeline | convert/merge endpoints fail if missing |
| `ffprobe` | merged artifact verification | merge validation reduced if missing |
| `grab` | native pooled HTTP downloader for direct media | YouTube-like or source-page flows still prefer `yt-dlp` when needed |

## Health Endpoint

`GET /health` reports:

- runtime and process info
- storage and RAM summary
- human-readable size strings for RAM, storage, cache, and temp usage
- cache entries and bytes
- temp storage usage
- active async jobs
- dependency readiness statuses

Use it for diagnostics and runtime visibility. Temp-storage tree stats are cached briefly to keep repeated health checks bounded.

## Security Controls

- SSRF-safe outbound validation via blocked host and CIDR rules
- Cloudflare Worker mirror host blocking for `workers.dev` and `*.workers.dev`
- redirect-hop validation for outbound HTTP fetches
- request-host validation for cookie-bearing requests and same-host cookie forwarding only
- max download size via `MAX_DOWNLOAD_BYTES`
- max output size via `MAX_OUTPUT_BYTES`
- max media duration via `MAX_MEDIA_DURATION`
- deterministic local workspace and artifact-store filesystem layout

## Logging

Structured log event names:

- `extract_stage`
- `select_stage`
- `download_stage`
- `merge_stage`
- `convert_stage`
- `dependency_readiness`

All request-scoped logs include `request_id`.

## Artifact Lifecycle

- sync endpoints create temp outputs and stream immediately
- async endpoints persist outputs into the artifact store
- artifact store writes a manifest per artifact directory
- expired artifacts are removed on access and later writes
- oldest artifacts are evicted when `ARTIFACT_MAX_BYTES` is exceeded

## Async Job Lifecycle

- jobs persist manifest JSON under `JOB_DIR`
- states: `pending`, `downloading`, `converting`, `merging`, `completed`, `failed`, `expired`
- `expired` means the job still exists but its artifact is no longer available from the artifact store
- completed jobs expose artifact metadata and can stream the artifact until expiration

## Recommended Production Baseline

- set explicit `ARTIFACT_DIR` and `JOB_DIR`
- keep `LOG_FORMAT=json`
- ensure `yt-dlp`, `ffmpeg`, and `ffprobe` are installed together
- monitor disk usage for artifact and workspace directories
- keep `JWT_EXPIRY` short (default `15m`) and rotate `WEB_BOOTSTRAP_SECRET` regularly
- expose `/api/web/session` only behind trusted frontend/proxy paths where possible

## Local Env Template

Use `env.example` in the repository root as a starter template for local setup.
