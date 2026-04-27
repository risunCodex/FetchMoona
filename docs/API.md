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
- `X-Signature`: HMAC-SHA256 signature
- `X-Timestamp`: Unix timestamp (must be within `WEB_SIGNATURE_MAX_AGE`)

### API Key Mode
When `system.settings['fetchmoona.api_key_required']` is `true`, routes under `/api/v1/*` require:
- Header: `X-API-Key: <api-key>`
- API keys validated against PostgreSQL `accounts.api_keys` table

## Endpoints

### Health Check

```http
GET /health
```

**Response:**
```json
{
  "status": "ok",
  "version": "2.2.0"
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
  "cookie": "optional-cookie-header"
}
```

**Response (200 OK):**
```json
{
  "platform": "youtube",
  "title": "Video Title",
  "thumbnail": "https://...",
  "duration": 180,
  "formats": [
    {
      "id": "22",
      "quality": "720p",
      "ext": "mp4",
      "filesize": 12345678,
      "url": "https://..."
    }
  ]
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
  "quality": "720p",
  "format": "mp4",
  "cookie": "optional-cookie-header"
}
```

**Response (200 OK - Direct Download):**
Binary file stream with `Content-Disposition: attachment; filename="..."`

**Response (202 Accepted - Async Job):**
```json
{
  "job_id": "abc123",
  "status": "processing"
}
```

### Check Job Status

```http
GET /api/v1/jobs/{job_id}
```

**Response:**
```json
{
  "id": "abc123",
  "state": "completed",
  "progress": 100,
  "artifact_url": "/api/v1/artifacts/abc123"
}
```

### Download Artifact

```http
GET /api/v1/artifacts/{artifact_id}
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
- Match key uses route pattern + optional role (`public`, `user`, `api_key`).
- Rules are managed from DownAria admin rate-limit page.
- When no rule matches a route/role, request is allowed.

**Rate limit response (429):**
```json
{
  "error": "rate limit exceeded"
}
```

Headers:
- `Retry-After`: Seconds until next allowed request

## Error Responses

All errors follow this format:

```json
{
  "error": "human_readable_message",
  "code": "error_code",
  "retryable": false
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
