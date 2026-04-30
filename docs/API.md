# Fetchmoona API Documentation

## Overview

Fetchmoona is a media extraction and download service supporting multiple platforms:
- YouTube, Twitter/X, Instagram, Facebook, TikTok, Pixiv, Threads
- Universal fallback via yt-dlp

## Base URL

```
http://localhost:8080
```

## Authentication

### Web Mode (HMAC)
Protected routes under `/api/v1/web/*` require HMAC signature headers from DownAria frontend:
- `X-DA-Timestamp`: Unix timestamp (must be within `WEB_SIGNATURE_MAX_AGE`)
- `X-DA-Nonce`: unique nonce per request
- `X-DA-Signature`: HMAC-SHA256 signature
- `X-DA-User-Id`: optional trusted user id

### Public API Mode
Routes under `/api/v1/*` are anonymous by default.
When `DATABASE_URL` is configured and `public.system_config['fetchmoona.api_key_required']` is true, `/api/v1/*` requires `X-API-Key` validated against `public.api_keys`.
Trusted frontend routes under `/api/v1/web/*` still use HMAC validation.

## Endpoints

### Health Check

```http
GET /health
```

**Response:**
```json
{
  "success": true,
  "response_time_ms": 1,
  "data": {
    "status": "ok"
  }
}
```

### Extract Metadata

```http
POST /api/v1/extract
Content-Type: application/json
```

**Request:**
```json
{
  "url": "https://youtube.com/watch?v=...",
  "auth": {
    "cookie": "optional-cookie-header"
  }
}
```

**Response (200 OK):**
```json
{
  "success": true,
  "response_time_ms": 12,
  "data": {
    "url": "https://youtube.com/watch?v=...",
    "platform": "youtube",
    "content_type": "video",
    "title": "Video Title",
    "thumbnail_url": "https://...",
    "media": [
      {
        "index": 0,
        "type": "video",
        "sources": [
          {
            "quality": "720p",
            "url": "https://...",
            "mime_type": "video/mp4",
            "file_size_bytes": 12345678,
            "is_progressive": true,
            "needs_merge": false
          }
        ]
      }
    ]
  }
}
```

### Download Media

```http
POST /api/v1/download
Content-Type: application/json
```

**Request:**
```json
{
  "url": "https://youtube.com/watch?v=...",
  "auth": {
    "cookie": "optional-cookie-header"
  }
}
```

**Response (200 OK - Direct Download):**
Binary file stream with `Content-Disposition: attachment; filename="..."`

**Response (202 Accepted - Async Job):**
```json
{
  "success": true,
  "response_time_ms": 3,
  "data": {
    "mode": "async",
    "job": {
      "id": "abc123",
      "state": "queued",
      "status_url": "/api/v1/jobs/abc123",
      "artifact_url": "/api/v1/jobs/abc123/artifact"
    }
  }
}
```

### Check Job Status

```http
GET /api/v1/jobs/{job_id}
```

**Response:**
```json
{
  "success": true,
  "response_time_ms": 2,
  "data": {
    "id": "abc123",
    "state": "completed",
    "artifact_url": "/api/v1/jobs/abc123/artifact",
    "status_url": "/api/v1/jobs/abc123"
  }
}
```

### Download Artifact

```http
GET /api/v1/jobs/{job_id}/artifact
```

**Response:**
Binary file stream

### Proxy Media

```http
GET /api/v1/proxy?url=https://...
```

Streams media from external URL with SSRF protection.

## Rate Limits

- Rate limits are loaded from PostgreSQL table `public.rate_limit_rules`.
- Match key uses route pattern + resolved role (`public`, `user`, `premium`, `premium_plus`, `admin`).
- API-key callers resolve role from the owning `public.users` row and admins bypass DB rate limits.
- Rules are managed from DownAria admin rate-limit page.
- When no rule matches a route/role, request is allowed.

**Rate limit response (429):**
```text
rate limit exceeded
```

Headers:
- `Retry-After`: Seconds until next allowed request

## Error Responses

All errors follow this format:

```json
{
  "success": false,
  "response_time_ms": 4,
  "error": {
    "kind": "invalid_input",
    "code": "error_code",
    "message": "human_readable_message",
    "retryable": false,
    "request_id": "req_123"
  }
}
```

### Common Error Codes

| Code | HTTP Status | Description |
|------|-------------|-------------|
| `invalid_input` | 400 | Invalid request parameters |
| `unauthorized` | 401 | Missing or invalid authentication |
| `rate_limit_exceeded` | 429 | Too many requests |
| `upstream_failure` | 502 | External service error |
| `internal_error` | 500 | Server error |

## Limits

- **Max download size**: `MAX_DOWNLOAD_BYTES` (default: 892MB)
- **Max output size**: `MAX_OUTPUT_BYTES` (default: 892MB)
- **Max duration**: `MAX_MEDIA_DURATION` (default: 119 minutes)
- **Job timeout**: `JOB_TIMEOUT` (default: 30 minutes)
- **Artifact TTL**: `ARTIFACT_TTL` (default: 30 minutes)

## Platform-Specific Notes

### YouTube
- Supports quality selection (144p - 4K)
- Automatic fallback to HLS when direct URLs fail
- Cookie support for age-restricted content

### Instagram/Facebook
- Requires valid cookies for private content
- Download concurrency limited to 2 connections

### Twitter/X
- Supports videos and images
- GIF conversion to MP4

### TikTok
- Watermark removal when possible
- Audio extraction supported
