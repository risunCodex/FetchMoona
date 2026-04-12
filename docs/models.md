# Data Models

## Extract Response

Top-level extract responses are shaped as:

- `source`
- `metadata`
- `media`

## Source

| Field | Type | Meaning |
| --- | --- | --- |
| `url` | string | original request URL |
| `platform` | string | resolved platform name |
| `extract_profile` | string | extraction path classification: `native` or `generic` |
| `content_type` | string | normalized content classification such as `post`, `video`, `image`, or `audio` |

## Metadata

| Field | Type | Meaning |
| --- | --- | --- |
| `title` | string | extracted title if available |
| `author` | object | extracted author metadata |
| `engagement` | object | unified engagement counters |
| `filename` | string | generated safe filename with extension and `_[DownAria]` branding suffix; Unicode scripts are preserved and reserved Windows device names are avoided |
| `thumbnail_url` | string | primary thumbnail when available |
| `visibility` | string | extraction-auth hint; `private` means request cookies were used during extraction, otherwise responses default to `public` |

## Author

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string | display name |
| `handle` | string | username or platform handle |
| `url` | string | author/profile URL |

## Media Item

| Field | Type | Meaning |
| --- | --- | --- |
| `index` | integer | original media ordering |
| `type` | string | `image`, `video`, or `audio` |
| `filename` | string | per-media filename; multi-item posts use indexed filenames like `_01`, `_02`, ... |
| `thumbnail_url` | string | media thumbnail |
| `file_size_bytes` | integer | summed item size when one or more source sizes are known |
| `sources` | array | available media sources |

## Media Source

| Field | Type | Meaning |
| --- | --- | --- |
| `format_id` | string | extractor-specific format identifier |
| `quality` | string | human-friendly quality label |
| `url` | string | direct media/source URL |
| `referer` | string | source page referer required for anti-hotlink downloads when applicable |
| `origin` | string | source page origin header when applicable |
| `mime_type` | string | response MIME type |
| `protocol` | string | transport/protocol hint such as `https`, `m3u8`, `dash` |
| `container` | string | media container such as `mp4`, `webm`, `m4a`, `jpg` |
| `video_codec` | string | video codec if present |
| `audio_codec` | string | audio codec if present |
| `width` | integer | width in pixels |
| `height` | integer | height in pixels |
| `duration_seconds` | number | media duration in seconds |
| `file_size_bytes` | integer | source size when known with enough confidence; omitted otherwise |
| `has_audio` | boolean | source contains audio |
| `has_video` | boolean | source contains video |
| `is_progressive` | boolean | source contains muxed audio+video |
| `needs_proxy` | boolean | source may require proxy handling |

## Async Job

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | string | persisted job id |
| `type` | string | `download`, `convert`, or `merge` |
| `state` | string | current lifecycle state |
| `created_at` | string | RFC3339 creation time |
| `updated_at` | string | RFC3339 last update time |
| `selected_formats` | array | selection metadata recorded for the completed job; merge jobs usually contain resolved source format ids, while smart download jobs may contain request quality/format plus resolved mode summary |
| `artifact` | object | artifact metadata when job completed |
| `error` | object | job failure metadata |
| `status_url` | string | relative polling URL for the job |
| `artifact_url` | string | relative artifact URL for completed-job retrieval |

## Engagement

| Field | Type | Meaning |
| --- | --- | --- |
| `views` | integer | total views when available |
| `likes` | integer | like or favorite count |
| `comments` | integer | comment or reply count |
| `shares` | integer | share, repost, or retweet count |
| `bookmarks` | integer | save or bookmark count |

## Artifact

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | string | artifact identifier |
| `path` | string | local filesystem path |
| `filename` | string | download filename |
| `content_type` | string | served MIME type |
| `content_bytes` | integer | artifact size |
| `created_at` | string | RFC3339 creation time |
| `expires_at` | string | artifact expiration time |

## Job Error

| Field | Type | Meaning |
| --- | --- | --- |
| `code` | string | specific job subcode |
| `message` | string | safe message |
| `retryable` | boolean | indicates whether a retry is likely safe |

## Health Response Highlights

| Field | Type | Meaning |
| --- | --- | --- |
| `status` | string | overall readiness status |
| `process.memory.heap_alloc_bytes` | integer | current heap allocation |
| `cache.entries` | integer | extraction cache entry count |
| `cache.bytes_used` | integer | extraction cache bytes |
| `jobs.active` | integer | active async jobs |
| `temp_storage.entries` | integer | temp/workspace item count |
| `dependencies` | object | dependency readiness map |

## Envelope Fields

| Field | Type | Meaning |
| --- | --- | --- |
| `success` | boolean | indicates success or failure |
| `response_time_ms` | integer | total server handling time for the request |
| `data` | object | success payload |
| `error` | object | error payload |
