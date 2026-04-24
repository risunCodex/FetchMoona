# Error Reference

## Envelope

All errors use this shape:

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

## Fields

- `kind`: stable high-level category
- `code`: specific subcode for client and operator handling
- `message`: safe client-facing message
- `retryable`: whether retry is usually safe
- `request_id`: correlation id from middleware/logs
- `response_time_ms`: total request handling time for the failed request

## Error Kinds

| Kind | Meaning | Typical HTTP |
| --- | --- | --- |
| `invalid_input` | request body, URL, or policy validation failed | `400` |
| `auth_required` | cookie or auth policy rejected the request | `401` |
| `unsupported_platform` | platform is not supported | `422` |
| `upstream_failure` | upstream media/source request failed | `502` |
| `extraction_failed` | extraction or selection failed | `500` |
| `download_failed` | download stage failed | `500` |
| `merge_failed` | merge stage or validation failed | `500` |
| `convert_failed` | convert stage failed | `500` |
| `timeout` | operation timed out | `504` |
| `internal` | internal dependency or runtime failure | `500` |

## Important Error Codes

### Input And Policy

| Code | Kind | Retryable | Meaning |
| --- | --- | --- | --- |
| `invalid_request_body` | `invalid_input` | no | JSON body invalid or unknown field present |
| `extract_url_required` | `invalid_input` | no | extract request missing `url` |
| `media_url_required` | `invalid_input` | no | media request missing required URL fields |
| `media_request_ambiguous` | `invalid_input` | no | request mixes a page URL with explicit media pair inputs |
| `method_not_allowed` | `invalid_input` | no | route does not allow the current HTTP method |
| `job_type_invalid` | `invalid_input` | no | async job type is not one of `download`, `convert`, `merge` |
| `cookie_too_large` | `invalid_input` | no | cookie header exceeds allowed size |
| `blocked_destination` | `invalid_input` | no | URL blocked by SSRF or platform policy |
| `blocked_mirror_worker` | `invalid_input` | no | URL host points to a blocked Cloudflare Worker mirror host |
| `output_too_large` | `invalid_input` | no | sync output exceeds configured output size limit |
| `media_duration_exceeded` | `invalid_input` | no | extracted media duration exceeds configured limit |
| `cookie_host_invalid` | `invalid_input` | no | request URL host is invalid for cookie use |

### Extraction And Selection

| Code | Kind | Retryable | Meaning |
| --- | --- | --- | --- |
| `extract_failed` | `extraction_failed` | no | generic extraction failure |
| `selector_empty_result` | `extraction_failed` | no | extraction returned no usable result |
| `selector_no_match` | `extraction_failed` | no | no source matched requested quality/format |
| `selector_candidate_missing` | `extraction_failed` | no | selected source was missing at execution time |

### Download

| Code | Kind | Retryable | Meaning |
| --- | --- | --- | --- |
| `download_url_required` | `invalid_input` | no | download URL missing |
| `download_service_unavailable` | `internal` | no | download service is not configured |
| `download_request_failed` | `upstream_failure` | yes | direct request to source failed |
| `download_preflight_failed` | `upstream_failure` | yes | direct media preflight request failed before full download |
| `download_preflight_status` | `upstream_failure` | maybe | preflight received an upstream error status |
| `download_preflight_invalid_content` | `upstream_failure` | yes | preflight response did not look like media content |
| `download_preflight_redirect_invalid` | `upstream_failure` | no | redirected final media URL failed outbound validation |
| `download_upstream_status` | `upstream_failure` | maybe | upstream returned error status |
| `download_save_failed` | `download_failed` | yes | failed while writing local artifact |
| `download_pair_incomplete` | `download_failed` | yes | pair download did not produce both artifacts |
| `download_command_failed` | `download_failed` | yes | external download tool failed |
| `download_output_missing` | `internal` | no | tool succeeded but expected output missing |
| `download_too_large` | `download_failed` | no | artifact exceeds configured download size limit |

### Convert

| Code | Kind | Retryable | Meaning |
| --- | --- | --- | --- |
| `convert_url_required` | `invalid_input` | no | convert URL missing |
| `convert_service_unavailable` | `internal` | no | convert service is not configured |
| `convert_output_create_failed` | `internal` | no | local output file creation failed |
| `convert_command_failed` | `convert_failed` | no | `ffmpeg` conversion failed |
| `convert_output_missing` | `internal` | no | expected converted output missing |
| `convert_validation_failed` | `convert_failed` | no | converted artifact failed validation with `ffprobe` |
| `convert_validation_missing_audio` | `convert_failed` | no | converted output is missing audio stream |
| `convert_validation_missing_video` | `convert_failed` | no | converted output is missing video stream |

### Merge

| Code | Kind | Retryable | Meaning |
| --- | --- | --- | --- |
| `merge_pair_required` | `invalid_input` | no | merge pair request missing `video_url` or `audio_url` |
| `merge_service_unavailable` | `internal` | no | merge service is not configured |
| `ffmpeg_unavailable` | `internal` | no | ffmpeg is unavailable for requested operation |
| `ytdlp_unavailable` | `internal` | no | yt-dlp is unavailable for requested operation |
| `merge_workspace_create_failed` | `internal` | no | merge workspace could not be created |
| `merge_output_create_failed` | `internal` | no | merge output file could not be created |
| `merge_command_failed` | `merge_failed` | no | `ffmpeg` merge failed |
| `merge_output_missing` | `internal` | no | expected merged output missing |
| `merge_output_too_large` | `merge_failed` | no | merged output exceeds configured size limit |
| `merge_validation_failed` | `merge_failed` | no | `ffprobe` command failed |
| `merge_validation_invalid_output` | `merge_failed` | no | `ffprobe` output invalid |
| `merge_validation_missing_video` | `merge_failed` | no | merged file missing video stream |
| `merge_validation_missing_audio` | `merge_failed` | no | merged file missing audio stream |
| `merge_quality_mismatch` | `merge_failed` | no | actual merged output was materially lower than requested quality |

### Jobs And Artifacts

| Code | Kind | Retryable | Meaning |
| --- | --- | --- | --- |
| `job_service_unavailable` | `internal` | no | job system not wired |
| `job_not_found` | `invalid_input` | no | requested job id missing |
| `artifact_missing` | `invalid_input` | no | artifact missing or expired |
| `artifact_open_failed` | `internal` | no | artifact file could not be opened for streaming |
| `artifact_store_failed` | `internal` | no | artifact store write failed |

## Handling Guidance

- retry only when `retryable` is `true`
- use `kind` for broad UI or client logic
- use `code` for precise branching and telemetry
- include `request_id` in support logs and bug reports
- hot/signed direct media URLs may expire quickly; clients should prefer a fresh extract/merge request over reusing old direct URLs
