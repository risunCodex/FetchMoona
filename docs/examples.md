# End-To-End Examples

Assume the service runs on `http://localhost:8080`.

## Extract Metadata

```bash
curl -X POST http://localhost:8080/api/v1/extract \
  -H "Content-Type: application/json" \
  -d '{
    "url": "https://x.com/user/status/123"
  }'
```

With request-scoped cookies:

```bash
curl -X POST http://localhost:8080/api/v1/extract \
  -H "Content-Type: application/json" \
  -d '{
    "url": "https://x.com/user/status/123",
    "auth": {
      "cookie": "ct0=...; auth_token=..."
    }
  }'
```

## Download A Direct Media URL

```bash
curl -X POST http://localhost:8080/api/v1/download \
  -H "Content-Type: application/json" \
  -o video.mp4 \
  -d '{
    "url": "https://cdn.example.com/video.mp4",
    "filename": "video.mp4",
    "platform": "youtube"
  }'
```

## Download Final 480p From A Source Page

```bash
curl -X POST http://localhost:8080/api/v1/download \
  -H "Content-Type: application/json" \
  -o video.mp4 \
  -d '{
    "url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
    "quality": "480p",
    "format": "mp4"
  }'
```

This primary endpoint automatically escalates to merge when the selected source uses separate audio and video.

## Request Async Download From The Primary Endpoint

```bash
curl -X POST http://localhost:8080/api/v1/download \
  -H "Content-Type: application/json" \
  -H "Prefer: respond-async" \
  -d '{
    "url": "https://soundcloud.com/johnsummit/all-the-time",
    "audio_only": true,
    "format": "m4a"
  }'
```

Example `202 Accepted` response:

```json
{
  "success": true,
  "response_time_ms": 12,
  "data": {
    "mode": "async",
    "job": {
      "id": "job_abcd1234",
      "state": "pending",
      "status_url": "/api/v1/jobs/job_abcd1234",
      "artifact_url": "/api/v1/jobs/job_abcd1234/artifact"
    }
  }
}
```

Recommended client behavior after `202`:

```bash
curl http://localhost:8080/api/v1/jobs/job_abcd1234
curl http://localhost:8080/api/v1/jobs/job_abcd1234/artifact -o track.m4a
```

## Convert To MP3

```bash
curl -X POST http://localhost:8080/api/v1/convert \
  -H "Content-Type: application/json" \
  -o audio.mp3 \
  -d '{
    "url": "https://cdn.example.com/video.mp4",
    "filename": "audio.mp3",
    "format": "mp3",
    "audio_only": true
  }'
```

## Merge From A Source Page

Advanced/backward-compatible endpoint. Most clients should prefer `/api/v1/download`.

```bash
curl -X POST http://localhost:8080/api/v1/merge \
  -H "Content-Type: application/json" \
  -o merged.mp4 \
  -d '{
    "url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
    "quality": "480p",
    "filename": "merged.mp4",
    "format": "mp4"
  }'
```

## Merge From Explicit Video + Audio URLs

Advanced endpoint for callers that already have explicit media URLs.

```bash
curl -X POST http://localhost:8080/api/v1/merge \
  -H "Content-Type: application/json" \
  -o merged.mp4 \
  -d '{
    "video_url": "https://cdn.example.com/video.mp4",
    "audio_url": "https://cdn.example.com/audio.m4a",
    "filename": "merged.mp4",
    "format": "mp4"
  }'
```

## Create An Async Merge Job

Advanced flow. Most clients should start from `/api/v1/download` and only use job URLs returned by a `202 Accepted` response.

```bash
curl -X POST http://localhost:8080/api/v1/jobs \
  -H "Content-Type: application/json" \
  -d '{
    "type": "merge",
    "url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
    "quality": "480p",
    "filename": "merged.mp4",
    "format": "mp4"
  }'
```

## Create An Async Smart Download Job

Advanced flow. Most clients should still call `/api/v1/download` first and let it auto-escalate.

```bash
curl -X POST http://localhost:8080/api/v1/jobs \
  -H "Content-Type: application/json" \
  -d '{
    "type": "download",
    "url": "https://soundcloud.com/johnsummit/all-the-time",
    "audio_only": true,
    "format": "m4a"
  }'
```

This uses the same orchestration as sync `/api/v1/download`, so the job may resolve to direct download, merge, or convert depending on the selected source.

Example response:

```json
{
  "success": true,
  "response_time_ms": 12,
  "data": {
    "id": "job_abcd1234",
    "type": "download",
    "state": "pending",
    "status_url": "/api/v1/jobs/job_abcd1234",
    "artifact_url": "/api/v1/jobs/job_abcd1234/artifact"
  }
}
```

## Poll A Job

```bash
curl http://localhost:8080/api/v1/jobs/job_abcd1234
```

Completed response example:

```json
{
  "success": true,
  "response_time_ms": 28,
  "data": {
    "id": "job_abcd1234",
    "type": "merge",
    "state": "completed",
    "selected_formats": ["135", "140"],
    "status_url": "/api/v1/jobs/job_abcd1234",
    "artifact_url": "/api/v1/jobs/job_abcd1234/artifact",
    "artifact": {
      "id": "artifact_1234",
      "filename": "merged.mp4",
      "content_type": "video/mp4",
      "content_bytes": 12345678
    }
  }
}
```

## Download An Async Artifact

```bash
curl http://localhost:8080/api/v1/jobs/job_abcd1234/artifact -o merged.mp4
```

## Check Health

```bash
curl http://localhost:8080/health
```

## Typical Failure Example

```bash
curl -X POST http://localhost:8080/api/v1/extract \
  -H "Content-Type: application/json" \
  -d '{
    "url": "https://example.com/private",
    "auth": {
      "cookie": "sid=..."
    }
  }'
```

Example error:

```json
{
  "success": false,
  "response_time_ms": 144,
  "error": {
    "kind": "invalid_input",
    "code": "cookie_host_invalid",
    "message": "cookie host is invalid",
    "retryable": false,
    "request_id": "4e7bb8f2f23c42a1"
  }
}
```

Unicode filename example:

```json
{
  "success": true,
  "response_time_ms": 512,
  "data": {
    "platform": "generic",
    "extract_profile": "generic",
    "title": "初音ミク 中文测试 Tiếng Việt 🌙",
    "filename": "初音ミク_中文测试_Tiếng_Việt_3208e5_[DownAria].mp4"
  }
}
```
