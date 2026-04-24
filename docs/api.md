# API Reference

## Authentication

Fetchmoona supports JWT authentication for web API integration.

See [Authentication Guide](./auth.md) for detailed implementation.

## Envelope

Base URL example: `http://localhost:8080`

Success response:

```json
{
  "success": true,
  "response_time_ms": 42,
  "data": {}
}
```

Error response:

```json
{
  "success": false,
  "response_time_ms": 184,
  "error": {
    "kind": "download_failed",
    "code": "download_command_failed",
    "message": "download failed",
    "retryable": true,
    "request_id": "4e7bb8f2f23c42a1"
  }
}
```

## Routes

### Public API (`/api/v1/*`)
Public endpoints by default, or API-key protected when `API_KEYS_JSON` is configured.

- `POST /api/v1/extract` - Extract media metadata
- `POST /api/v1/download` - Download media (sync/async)
- `POST /api/v1/merge` - Merge video + audio
- `GET /api/v1/jobs/{id}` - Get job status
- `GET /api/v1/jobs/{id}/artifact` - Download job artifact

### Web API (`/api/web/*`)
Available when `JWT_SECRET`, `WEB_CLIENT_IDS`, and `WEB_BOOTSTRAP_SECRET` are configured.

- `POST /api/web/session` - Create JWT session (requires `X-Web-Key`)
- `POST /api/web/extract` - Extract media metadata
- `POST /api/web/download` - Download media (sync/async)
- `POST /api/web/merge` - Merge video + audio
- `GET /api/web/jobs/{id}` - Get job status
- `GET /api/web/jobs/{id}/artifact` - Download job artifact

### Health
- `GET /health` - Service health (no auth required)

---

### `GET /health`

Returns service health, dependency readiness, cache stats, temp storage stats, and active job count.

Key fields:

- `status`
- `jobs.active`
- `cache.entries`
- `cache.bytes_used`
- `cache.bytes_used_human`
- `temp_storage.root`
- `temp_storage.bytes_used_human`
- `dependencies.yt_dlp`
- `dependencies.ffmpeg`
- `dependencies.ffprobe`
- `dependencies.grab`

Example:

```bash
curl http://localhost:8080/health
```

### `POST /api/web/session`

Creates a JWT session token for web API access. Requires the shared web bootstrap key in the `X-Web-Key` header.

Request:

```json
{
  "client_id": "downaria-web"
}
```

Response:

```json
{
  "success": true,
  "response_time_ms": 5,
  "data": {
    "token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9...",
    "expires_in": 3600
  }
}
```

Use the token in subsequent requests:

```bash
# Option 1: Authorization header
curl -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://x.com/user/status/123"}' \
  http://localhost:8080/api/web/extract

# Option 2: Cookie
curl -b "session=<token>" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://x.com/user/status/123"}' \
  http://localhost:8080/api/web/extract
```

### `POST /api/v1/extract`

Extracts metadata from a supported URL.

Request:

```json
{
  "url": "https://x.com/user/status/123",
  "auth": {
    "cookie": "ct0=...; auth_token=..."
  }
}
```

Cookie support notes:

- cookies are sent only from the frontend via request headers
- cookies are accepted for requests whose URL has a valid host
- cookies are not intended to cross host boundaries; media/CDN fetches strip them when the source host differs from the page host

Response highlights:

- `source.url`
- `source.platform`
- `source.extract_profile`
- `source.content_type`
- `metadata.author`
- `metadata.filename`
- `metadata.engagement`
- `metadata.thumbnail_url`
- `media[]`
- `media[].filename`
- `media[].sources[]`

Notes:

- `content_type` is normalized from the final media shape; mixed posts stay `post`
- `extract_profile` is `native` for platform-specific extractors and `generic` for universal `yt-dlp` extraction
- `filename` is sanitized for attachment safety, supports Unicode scripts in JSON/download names, avoids reserved Windows device names, and always includes `_[DownAria]` before the extension
- `media[].filename` is the final per-item filename; multi-item posts use indexed filenames such as `_01`, `_02`, etc.
- extract responses are grouped into `source`, `metadata`, and `media` sections
- `metadata.visibility` is an extraction-auth hint: requests that use cookies are reported as `private`; no-cookie extraction defaults to `public`
- all JSON envelopes include `response_time_ms`

Important source fields:

- `format_id`
- `quality`
- `url`
- `referer`
- `origin`
- `mime_type`
- `container`
- `protocol`
- `has_audio`
- `has_video`
- `is_progressive`
- `duration_seconds`
- `file_size_bytes`

`file_size_bytes` on media sources means source size when the extractor can determine it confidently. It does not promise final artifact size.

Example:

```bash
curl -X POST http://localhost:8080/api/v1/extract \
  -H "Content-Type: application/json" \
  -d '{
    "url": "https://x.com/user/status/123"
  }'
```

### `POST /api/v1/download`

Downloads the final artifact and automatically escalates to direct download, merge, or conversion based on the request.

Request:

```json
{
  "url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
  "quality": "480p",
  "format": "mp4",
  "filename": "video.mp4",
  "async": false
}
```

Behavior:

- for direct media URLs, prefers native pooled Go downloading via `grab`
- for source page URLs, automatically extracts candidates and escalates to merge when separate audio/video is required
- for audio-only or conversion requests, automatically uses the convert pipeline
- can automatically escalate to async job mode and return `202 Accepted` when requested with `async: true`, `Prefer: respond-async`, or when the request is likely long-running
- preserves request headers such as `Referer` and `Origin` when provided/required by selected sources
- enforces URL and size policy
- returns attachment stream synchronously
- sets `X-Fetchmoona-Mode` to the resolved execution path such as `direct`, `progressive`, `separate`, `fallback`, `convert`, `audio_direct`, `audio_convert`, or `explicit_pair`
- sets `X-Fetchmoona-Downloader` to the backend downloader path when known, such as `grab`, `ytdlp`, `ffmpeg`, or a combined pair like `grab+ytdlp`

Example:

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

Primary client flow:

- call `/api/v1/extract` to preview metadata and qualities
- call `/api/v1/download` to get the final artifact
- if `/api/v1/download` returns `202`, poll the returned job URLs instead of calling `/api/v1/jobs` first
- use `/api/v1/merge` only for advanced or explicit pair workflows

Client handling recommendation:

- treat `/api/v1/download` as the only primary artifact endpoint
- if the response is `200`, consume the streamed file immediately
- if the response is `202`, follow `data.job.status_url` until completion, then fetch `data.job.artifact_url`
- reserve direct `/api/v1/jobs` creation for advanced callers that explicitly want job-first behavior

### `POST /api/v1/convert`

Converts a source URL using `ffmpeg` and streams the result back.

Request:

```json
{
  "url": "https://cdn.example.com/video.mp4",
  "filename": "audio.mp3",
  "format": "mp3",
  "audio_only": true,
  "user_agent": "Mozilla/5.0"
}
```

Behavior:

- uses `ffmpeg`
- supports audio-only extraction
- enforces output size policy
- returns attachment stream synchronously

Example:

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

### `POST /api/v1/merge`

Merges media either from a source page URL or explicit `video_url + audio_url`.

Source-page request:

```json
{
  "url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
  "quality": "480p",
  "filename": "rickroll-480p.mp4",
  "format": "mp4"
}
```

Explicit pair request:

```json
{
  "video_url": "https://...",
  "audio_url": "https://...",
  "filename": "merged.mp4",
  "format": "mp4"
}
```

Behavior:

- extracts candidates first for source-page URLs
- applies deterministic source ranking
- prefers progressive MP4 with audio when possible
- otherwise downloads selected `video + audio` pair and merges locally
- reuses deterministic workspace artifacts on retry/re-run
- preflights direct media candidates before full download and falls back to `yt-dlp -f` when direct hot links look stale
- validates merged output with `ffprobe`
- rejects outputs that materially undershoot the requested quality when actual probed height is too low

Examples:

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

### `POST /api/v1/jobs`

Creates an async `download`, `convert`, or `merge` job.

Behavior:

- async `download` jobs use the same smart orchestration as sync `/api/v1/download`
- a `download` job may resolve to direct download, merge, or convert depending on the request
- `selected_formats` is selection metadata captured for the completed job; merge jobs usually expose resolved source format ids, while smart download jobs may expose requested quality/format plus the resolved mode summary
- most clients should not call this endpoint first for downloads; prefer `/api/v1/download` and only use returned job URLs when it responds with `202`

Request:

```json
{
  "type": "merge",
  "url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
  "quality": "480p",
  "filename": "rickroll-480p.mp4",
  "format": "mp4"
}
```

Response:

```json
{
  "success": true,
  "data": {
    "id": "job_abcd1234",
    "type": "merge",
    "state": "pending",
    "status_url": "/api/v1/jobs/job_abcd1234",
    "artifact_url": "/api/v1/jobs/job_abcd1234/artifact"
  }
}
```

Example:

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

### `GET /api/v1/jobs/{id}`

Returns persisted job state.

Key fields:

- `id`
- `type`
- `state`
- `selected_formats`
- `artifact`
- `error`
- `status_url`
- `artifact_url`

Example:

```bash
curl http://localhost:8080/api/v1/jobs/job_abcd1234
```

### `GET /api/v1/jobs/{id}/artifact`

Streams the completed artifact if it still exists in the artifact store. If the artifact has already been cleaned up, the job may remain but its state is surfaced as `expired` and artifact retrieval returns `artifact_missing`.

Example:

```bash
curl http://localhost:8080/api/v1/jobs/job_abcd1234/artifact -o merged.mp4
```

## Job States

- `pending`
- `downloading`
- `converting`
- `merging`
- `completed`
- `failed`
- `expired`

`expired` means the job record still exists but its stored artifact is no longer available.

## Real Extract Examples

The following examples are trimmed from successful real-world `POST /api/v1/extract` calls against the current implementation.

### TikTok Video

Source URL:

`https://www.tiktok.com/@purrinchu_/video/7530618880482413831`

```json
{
  "success": true,
  "response_time_ms": 2900,
  "data": {
    "source": {
      "url": "https://www.tiktok.com/@purrinchu_/video/7530618880482413831",
      "platform": "tiktok",
      "extract_profile": "native",
      "content_type": "video"
    },
    "metadata": {
      "title": "mengeluarkan draft 💚 #baizhiwutheringwaves #baizhicosplay #cosplayers",
      "author": {
        "name": "purrinchu 💚",
        "handle": "purrinchuu"
      },
      "engagement": {
        "views": 17973,
        "likes": 4792,
        "comments": 36,
        "shares": 119
      },
      "filename": "purrinchuu_mengeluarkan_draft_baizhiwutheringwaves_baizhicosplay_cosplayers_01a7c8_[DownAria].mp4",
      "thumbnail_url": "https://p19-common-sign.tiktokcdn-us.com/.../feed_cover",
      "visibility": "public"
    },
    "media": [
      {
        "index": 0,
        "type": "video",
        "thumbnail_url": "https://p19-common-sign.tiktokcdn-us.com/.../feed_cover",
        "file_size_bytes": 1827556,
        "sources": [
          {
            "format_id": "hd",
            "quality": "hd",
            "url": "https://v16m-default.tiktokcdn-us.com/...",
            "referer": "https://www.tiktok.com/@purrinchu_/video/7530618880482413831",
            "origin": "https://www.tiktok.com",
            "mime_type": "video/mp4",
            "protocol": "https",
            "container": "mp4",
            "duration_seconds": 11,
            "file_size_bytes": 1827556,
            "has_audio": true,
            "has_video": true,
            "is_progressive": true
          }
        ]
      }
    ]
  }
}
```

### Instagram Single Image Post

Source URL:

`https://www.instagram.com/p/DL960zphd5I/`

```json
{
  "success": true,
  "response_time_ms": 1501,
  "data": {
    "source": {
      "url": "https://www.instagram.com/p/DL960zphd5I/",
      "platform": "instagram",
      "extract_profile": "native",
      "content_type": "image"
    },
    "metadata": {
      "title": "お気に入りすぎて載せちゃうぞ~💖 ギャル！！\n\n#gal #cosplay #コスプレ #코스프레 #갸루 #ドット絵 #픽셀",
      "author": {
        "name": "プリンちゃん🍮",
        "handle": "purinn_cos"
      },
      "engagement": {
        "likes": 4051
      },
      "filename": "purinn_cos_お気に入りすぎて載せちゃうぞ_ギャル_gal_cosplay_コス_9a61db_[DownAria].jpg",
      "thumbnail_url": "https://instagram.fcgk12-2.fna.fbcdn.net/...jpg",
      "visibility": "public"
    },
    "media": [
      {
        "index": 0,
        "type": "image",
        "thumbnail_url": "https://instagram.fcgk12-2.fna.fbcdn.net/...jpg",
        "file_size_bytes": 485915,
        "sources": [
          {
            "quality": "original",
            "url": "https://instagram.fcgk12-2.fna.fbcdn.net/...jpg",
            "referer": "https://www.instagram.com/p/DL960zphd5I/",
            "origin": "https://www.instagram.com",
            "mime_type": "image/jpeg",
            "protocol": "https",
            "container": "jpg",
            "file_size_bytes": 485915
          }
        ]
      }
    ]
  }
}
```

### Instagram Carousel Post

Source URL:

`https://www.instagram.com/p/DK3aGIihy2X/`

```json
{
  "success": true,
  "response_time_ms": 4264,
  "data": {
    "source": {
      "url": "https://www.instagram.com/p/DK3aGIihy2X/",
      "platform": "instagram",
      "extract_profile": "native",
      "content_type": "image"
    },
    "metadata": {
      "title": "AME CHAN FROM NEEDY STREAMER OVERLOAD❤️‍🩹\n#needygirloverdose #ndgo #needystreameroverload #amechan #cosplay #コスプレ #코스프레 #니디걸오버도즈",
      "author": {
        "name": "プリンちゃん🍮",
        "handle": "purinn_cos"
      },
      "engagement": {
        "likes": 23686
      },
      "filename": "purinn_cos_AME_CHAN_FROM_NEEDY_STREAMER_OVERLOAD_️_needygirloverdose_ndgo_needyst_5226ac_[DownAria].jpg",
      "thumbnail_url": "https://instagram.fcgk12-2.fna.fbcdn.net/...jpg",
      "visibility": "public"
    },
    "media": [
      {
        "index": 0,
        "type": "image",
        "file_size_bytes": 224048,
        "sources": [
          {
            "quality": "original",
            "container": "jpg",
            "file_size_bytes": 224048
          }
        ]
      },
      {
        "index": 1,
        "type": "image",
        "file_size_bytes": 285424,
        "sources": [
          {
            "quality": "original",
            "container": "jpg",
            "file_size_bytes": 285424
          }
        ]
      },
      {
        "index": 2,
        "type": "image",
        "file_size_bytes": 184960,
        "sources": [
          {
            "quality": "original",
            "container": "jpg",
            "file_size_bytes": 184960
          }
        ]
      },
      {
        "index": 3,
        "type": "image",
        "file_size_bytes": 251190,
        "sources": [
          {
            "quality": "original",
            "container": "jpg",
            "file_size_bytes": 251190
          }
        ]
      },
      {
        "index": 4,
        "type": "image",
        "file_size_bytes": 284896,
        "sources": [
          {
            "quality": "original",
            "container": "jpg",
            "file_size_bytes": 284896
          }
        ]
      },
      {
        "index": 5,
        "type": "image",
        "file_size_bytes": 228340,
        "sources": [
          {
            "quality": "original",
            "container": "jpg",
            "file_size_bytes": 228340
          }
        ]
      },
      {
        "index": 6,
        "type": "image",
        "file_size_bytes": 216979,
        "sources": [
          {
            "quality": "original",
            "container": "jpg",
            "file_size_bytes": 216979
          }
        ]
      }
    ]
  }
}
```

### Facebook Reel / Video Post

Source URL:

`https://www.facebook.com/share/r/1CSN3k2ESC/`

```json
{
  "success": true,
  "response_time_ms": 6658,
  "data": {
    "source": {
      "url": "https://www.facebook.com/share/r/1CSN3k2ESC/",
      "platform": "facebook",
      "extract_profile": "native",
      "content_type": "video"
    },
    "metadata": {
      "title": "Sparkle Cosplay ...",
      "author": {
        "name": "英林"
      },
      "engagement": {
        "views": 37000,
        "likes": 3300
      },
      "filename": "英林_Sparkle_Cosplay_扮演者的名字_Cosplayer_西西西西西西子_来_8d45b2_[DownAria].mp4",
      "thumbnail_url": "https://scontent.fcgk12-2.fna.fbcdn.net/...jpg",
      "visibility": "public"
    },
    "media": [
      {
        "index": 0,
        "type": "video",
        "file_size_bytes": 24350150,
        "sources": [
          {
            "quality": "HD",
            "container": "mp4",
            "protocol": "https",
            "has_audio": true,
            "has_video": true,
            "is_progressive": true,
            "file_size_bytes": 4395355
          },
          {
            "quality": "SD",
            "container": "mp4",
            "protocol": "https",
            "has_audio": true,
            "has_video": true,
            "is_progressive": true,
            "file_size_bytes": 772941
          }
        ]
      }
    ]
  }
}
```

### Facebook Gallery Post

Source URL:

`https://www.facebook.com/share/p/1Bv1HyCWuw/`

```json
{
  "success": true,
  "response_time_ms": 2357,
  "data": {
    "source": {
      "url": "https://www.facebook.com/share/p/1Bv1HyCWuw/",
      "platform": "facebook",
      "extract_profile": "native",
      "content_type": "image"
    },
    "metadata": {
      "title": "Machi Doll",
      "author": {
        "name": "Machi Doll"
      },
      "engagement": {
        "likes": 5240,
        "comments": 36,
        "shares": 206
      },
      "filename": "Machi_Doll_Machi_Doll_28c8bc_[DownAria].jpg",
      "thumbnail_url": "https://scontent.fcgk12-2.fna.fbcdn.net/...jpg",
      "visibility": "public"
    },
    "media": [
      {
        "index": 0,
        "type": "image",
        "file_size_bytes": 356086,
        "sources": [
          {
            "quality": "Original",
            "container": "jpg",
            "file_size_bytes": 356086
          }
        ]
      },
      {
        "index": 1,
        "type": "image",
        "file_size_bytes": 402923,
        "sources": [
          {
            "quality": "Original",
            "container": "jpg",
            "file_size_bytes": 402923
          }
        ]
      },
      {
        "index": 2,
        "type": "image",
        "file_size_bytes": 354487,
        "sources": [
          {
            "quality": "Original",
            "container": "jpg",
            "file_size_bytes": 354487
          }
        ]
      },
      {
        "index": 3,
        "type": "image",
        "file_size_bytes": 391264,
        "sources": [
          {
            "quality": "Original",
            "container": "jpg",
            "file_size_bytes": 391264
          }
        ]
      }
    ]
  }
}
```

### Pixiv Multi-Image Artwork

Source URL:

`https://www.pixiv.net/en/artworks/141491625`

```json
{
  "success": true,
  "response_time_ms": 2138,
  "data": {
    "source": {
      "url": "https://www.pixiv.net/en/artworks/141491625",
      "platform": "pixiv",
      "extract_profile": "native",
      "content_type": "image"
    },
    "metadata": {
      "title": "Jinhsi",
      "author": {
        "name": "WHD",
        "handle": "whatdesigner"
      },
      "engagement": {
        "views": 346,
        "likes": 13,
        "bookmarks": 28
      },
      "filename": "whatdesigner_Jinhsi_f046b3_[DownAria].jpg",
      "thumbnail_url": "https://i.pximg.net/img-original/..._p0.jpg",
      "visibility": "public"
    },
    "media": [
      {
        "index": 0,
        "type": "image",
        "thumbnail_url": "https://i.pximg.net/img-original/..._p0.jpg",
        "sources": [
          {
            "quality": "original",
            "url": "https://i.pximg.net/img-original/..._p0.jpg",
            "referer": "https://www.pixiv.net/",
            "origin": "https://www.pixiv.net",
            "mime_type": "image/jpeg",
            "protocol": "https",
            "container": "jpg"
          }
        ]
      },
      {
        "index": 1,
        "type": "image"
      },
      {
        "index": 2,
        "type": "image"
      }
    ]
  }
}
```

### Threads Video Post

Source URL:

`https://www.threads.com/@_amit_edition_/post/DU2-yjvEwEM?xmt=AQF0xajPiosMW2Mk0z2Da6yDhKSTYI0X5Bn4_Z85tchC9w`

```json
{
  "success": true,
  "response_time_ms": 3330,
  "data": {
    "source": {
      "url": "https://www.threads.com/@_amit_edition_/post/DU2-yjvEwEM?xmt=AQF0xajPiosMW2Mk0z2Da6yDhKSTYI0X5Bn4_Z85tchC9w",
      "platform": "threads",
      "extract_profile": "native",
      "content_type": "video"
    },
    "metadata": {
      "title": "ད°𝙰𝙼𝙸𝚃°ཌ (@_amit_edition_) on Threads",
      "author": {
        "handle": "_amit_edition_"
      },
      "engagement": {
        "likes": 13,
        "shares": 4
      },
      "filename": "amit_edition_ད_𝙰𝙼𝙸𝚃_ཌ_amit_edition_on_Threads_e94bad_[DownAria].mp4",
      "thumbnail_url": "https://scontent.cdninstagram.com/...jpg",
      "visibility": "public"
    },
    "media": [
      {
        "index": 0,
        "type": "video",
        "file_size_bytes": 7648749,
        "sources": [
          {
            "quality": "hd",
            "url": "https://instagram.fcgk12-1.fna.fbcdn.net/...mp4",
            "referer": "https://www.threads.com/@_amit_edition_/post/DU2-yjvEwEM?...",
            "origin": "https://www.threads.com",
            "mime_type": "video/mp4",
            "protocol": "https",
            "container": "mp4",
            "file_size_bytes": 7648749,
            "has_audio": true,
            "has_video": true,
            "is_progressive": true
          }
        ]
      }
    ]
  }
}
```
