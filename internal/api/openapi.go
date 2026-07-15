package api

import (
	"encoding/json"
	"net/http"
)

// GenerateOpenAPISpec returns the OpenAPI 3.0 specification for the FetchMoona API.
// The spec is manually constructed for full control over schema definitions and documentation.
func generateOpenAPISpec() map[string]interface{} {
	return map[string]interface{}{
		"openapi": "3.0.3",
		"info": map[string]interface{}{
			"title": "FetchMoona API",
			"description": `Media extraction and download backend for DownAria. Supports native platform extractors plus yt-dlp universal fallback.

## Browser-only ingress
Media extraction, downloads, merge/convert, and API-key lifecycle operations are available only through the DownAria browser application. The application signs its server-to-server requests with HMAC V2 and binds authenticated account operations to the Nuxt console session. Direct HTTP clients must not call backend media routes.`,
			"version": "3.1.0",
			"contact": map[string]interface{}{
				"name": "DownAria Project",
			},
		},
		"servers": []map[string]interface{}{
			{
				"url":         "http://localhost:8080",
				"description": "Local development server",
			},
			{
				"url":         "https://api.downaria.web.id",
				"description": "Production server",
			},
		},
		"security": nil,
		"paths": map[string]interface{}{
			"/health": map[string]interface{}{
				"get": map[string]interface{}{
					"summary":     "Health check",
					"description": "Returns server status, version, uptime, memory usage, and download statistics. No authentication required.",
					"operationId": "getHealth",
					"security":    []map[string]interface{}{},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "Server health status",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/SuccessResponse",
									},
								},
							},
						},
					},
				},
			},
			"/v1/extract": map[string]interface{}{
				"post": map[string]interface{}{
					"summary":     "Extract media metadata",
					"description": "Extracts media metadata from a URL. X-User-API-Key is optional; callers without one use the guest quota.",
					"operationId": "extractMedia",
					"requestBody": map[string]interface{}{
						"required": true,
						"content": map[string]interface{}{
							"application/json": map[string]interface{}{
								"schema": map[string]interface{}{
									"$ref": "#/components/schemas/ExtractRequest",
								},
							},
						},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "Extraction successful",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ExtractResponse",
									},
								},
							},
						},
						"400": map[string]interface{}{
							"description": "Invalid request",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
						"401": map[string]interface{}{
							"description": "Unauthorized",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
						"503": map[string]interface{}{
							"description": "Circuit breaker open",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
			},
			"/v1/download": map[string]interface{}{
				"post": map[string]interface{}{
					"summary":     "Start download",
					"description": "Starts a new download task. Returns a task ID for tracking progress.",
					"operationId": "startDownload",
					"requestBody": map[string]interface{}{
						"required": true,
						"content": map[string]interface{}{
							"application/json": map[string]interface{}{
								"schema": map[string]interface{}{
									"$ref": "#/components/schemas/DownloadRequest",
								},
							},
						},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "Download started",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/DownloadStartResponse",
									},
								},
							},
						},
						"400": map[string]interface{}{
							"description": "Invalid request",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
						"429": map[string]interface{}{
							"description": "Rate limit exceeded",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
			},
			"/v1/download/{id}": map[string]interface{}{
				"get": map[string]interface{}{
					"summary":     "Get download status",
					"description": "Returns the current status of a download task.",
					"operationId": "getDownloadStatus",
					"parameters": []map[string]interface{}{
						{
							"name":        "id",
							"in":          "path",
							"required":    true,
							"description": "Task ID",
							"schema": map[string]interface{}{
								"type": "string",
							},
						},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "Task status",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/DownloadStatusResponse",
									},
								},
							},
						},
						"404": map[string]interface{}{
							"description": "Task not found",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
				"delete": map[string]interface{}{
					"summary":     "Cancel download",
					"description": "Cancels a download task and cleans up resources.",
					"operationId": "cancelDownload",
					"parameters": []map[string]interface{}{
						{
							"name":        "id",
							"in":          "path",
							"required":    true,
							"description": "Task ID",
							"schema": map[string]interface{}{
								"type": "string",
							},
						},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "Download cancelled",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/DownloadCancelResponse",
									},
								},
							},
						},
						"404": map[string]interface{}{
							"description": "Task not found",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
			},
			"/v1/download/{id}/file": map[string]interface{}{
				"get": map[string]interface{}{
					"summary":     "Download file",
					"description": "Streams the completed download file. Supports optional signature parameter for anti-hotlinking.",
					"operationId": "downloadFile",
					"parameters": []map[string]interface{}{
						{
							"name":        "id",
							"in":          "path",
							"required":    true,
							"description": "Task ID",
							"schema": map[string]interface{}{
								"type": "string",
							},
						},
						{
							"name":        "signature",
							"in":          "query",
							"required":    false,
							"description": "HMAC-SHA256 signature for anti-hotlinking (optional)",
							"schema": map[string]interface{}{
								"type": "string",
							},
						},
						{
							"name":        "expires",
							"in":          "query",
							"required":    false,
							"description": "Signature expiry timestamp (Unix seconds)",
							"schema": map[string]interface{}{
								"type":   "integer",
								"format": "int64",
							},
						},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "File download",
							"content": map[string]interface{}{
								"application/octet-stream": map[string]interface{}{
									"schema": map[string]interface{}{
										"type":   "string",
										"format": "binary",
									},
								},
							},
						},
						"403": map[string]interface{}{
							"description": "Invalid or expired signature",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
						"404": map[string]interface{}{
							"description": "Task not found or file unavailable",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
						"409": map[string]interface{}{
							"description": "Download not completed yet",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
			},
			"/v1/merge": map[string]interface{}{
				"post": map[string]interface{}{
					"summary":     "Merge video and audio",
					"description": "Downloads video and audio files, then merges them using ffmpeg.",
					"operationId": "mergeMedia",
					"requestBody": map[string]interface{}{
						"required": true,
						"content": map[string]interface{}{
							"application/json": map[string]interface{}{
								"schema": map[string]interface{}{
									"$ref": "#/components/schemas/MergeRequest",
								},
							},
						},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "Merge successful",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/MergeResponse",
									},
								},
							},
						},
						"400": map[string]interface{}{
							"description": "Invalid request",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
						"503": map[string]interface{}{
							"description": "FFmpeg unavailable",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
			},
			"/v1/convert": map[string]interface{}{
				"post": map[string]interface{}{
					"summary":     "Convert media format",
					"description": "Downloads a media file and converts it to the specified format using ffmpeg.",
					"operationId": "convertMedia",
					"requestBody": map[string]interface{}{
						"required": true,
						"content": map[string]interface{}{
							"application/json": map[string]interface{}{
								"schema": map[string]interface{}{
									"$ref": "#/components/schemas/ConvertRequest",
								},
							},
						},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "Conversion successful",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/MergeResponse",
									},
								},
							},
						},
						"400": map[string]interface{}{
							"description": "Invalid request",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
						"503": map[string]interface{}{
							"description": "FFmpeg unavailable",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
			},
			"/v1/auth/keys": map[string]interface{}{
				"post": map[string]interface{}{
					"summary":     "Generate new API key",
					"description": "Generates a new API key for the authenticated user. The key is returned only once.",
					"operationId": "generateAPIKey",
					"requestBody": map[string]interface{}{
						"required": true,
						"content": map[string]interface{}{
							"application/json": map[string]interface{}{
								"schema": map[string]interface{}{
									"$ref": "#/components/schemas/GenerateKeyRequest",
								},
							},
						},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "API key generated",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/GenerateKeyResponse",
									},
								},
							},
						},
						"401": map[string]interface{}{
							"description": "Unauthorized",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
				"get": map[string]interface{}{
					"summary":     "List API keys",
					"description": "Lists all API keys for the authenticated user.",
					"operationId": "listAPIKeys",
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "API keys list",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ListKeysResponse",
									},
								},
							},
						},
						"401": map[string]interface{}{
							"description": "Unauthorized",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
			},
			"/v1/auth/keys/{id}": map[string]interface{}{
				"delete": map[string]interface{}{
					"summary":     "Revoke API key",
					"description": "Revokes an API key for the authenticated user.",
					"operationId": "revokeAPIKey",
					"parameters": []map[string]interface{}{
						{
							"name":        "id",
							"in":          "path",
							"required":    true,
							"description": "API key ID",
							"schema": map[string]interface{}{
								"type": "string",
							},
						},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "API key revoked",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/RevokeKeyResponse",
									},
								},
							},
						},
						"401": map[string]interface{}{
							"description": "Unauthorized",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
						"404": map[string]interface{}{
							"description": "API key not found",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
			},
			"/v1/openapi.json": map[string]interface{}{
				"get": map[string]interface{}{
					"summary":     "Get OpenAPI specification",
					"description": "Returns the OpenAPI 3.0 specification for this API.",
					"operationId": "getOpenAPISpec",
					"security":    []map[string]interface{}{},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": "OpenAPI specification",
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{
										"type": "object",
									},
								},
							},
						},
					},
				},
			},
		},
		"components": map[string]interface{}{
			"securitySchemes": map[string]interface{}{
				"UserAPIKey": map[string]interface{}{
					"type":        "apiKey",
					"in":          "header",
					"name":        "X-User-API-Key",
					"description": "Public API key for user authentication. Issued through the DownAria console.",
				},
			},
			"schemas": map[string]interface{}{
				"SuccessResponse": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"ok": map[string]interface{}{
							"type": "boolean",
						},
						"data": map[string]interface{}{
							"type": "object",
						},
						"response_time_ms": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
					},
				},
				"ErrorResponse": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"ok": map[string]interface{}{
							"type": "boolean",
						},
						"error": map[string]interface{}{
							"type":        "string",
							"description": "Error code",
						},
						"message": map[string]interface{}{
							"type":        "string",
							"description": "Human-readable error message",
						},
						"response_time_ms": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
					},
				},
				"ExtractRequest": map[string]interface{}{
					"type":     "object",
					"required": []string{"url"},
					"properties": map[string]interface{}{
						"url": map[string]interface{}{
							"type":        "string",
							"format":      "uri",
							"description": "URL to extract media from",
						},
					},
				},
				"ExtractResponse": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"ok": map[string]interface{}{
							"type": "boolean",
						},
						"data": map[string]interface{}{
							"$ref": "#/components/schemas/ExtractResult",
						},
						"response_time_ms": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
					},
				},
				"ExtractResult": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"platform": map[string]interface{}{
							"type":        "string",
							"description": "Platform name (twitter, facebook, instagram, etc.)",
						},
						"type": map[string]interface{}{
							"type":        "string",
							"description": "Content type (video, image, carousel, reel, story, post, ugoira)",
						},
						"extract_profile": map[string]interface{}{
							"type":        "string",
							"description": "Extraction profile (risuncode.native or external.dlp)",
						},
						"post_id": map[string]interface{}{
							"type": "string",
						},
						"author_id": map[string]interface{}{
							"type": "string",
						},
						"title": map[string]interface{}{
							"type": "string",
						},
						"author": map[string]interface{}{
							"type": "string",
						},
						"thumbnail": map[string]interface{}{
							"type":        "string",
							"format":      "uri",
							"description": "Thumbnail URL",
						},
						"duration": map[string]interface{}{
							"type":        "number",
							"format":      "double",
							"description": "Duration in seconds",
						},
						"media": map[string]interface{}{
							"type": "array",
							"items": map[string]interface{}{
								"$ref": "#/components/schemas/MediaItem",
							},
						},
						"stats": map[string]interface{}{
							"$ref": "#/components/schemas/Engagement",
						},
					},
				},
				"MediaItem": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"quality": map[string]interface{}{
							"type":        "string",
							"description": "Quality label (1080p, 720p, original, etc.)",
						},
						"url": map[string]interface{}{
							"type":        "string",
							"format":      "uri",
							"description": "Direct download URL",
						},
						"audio_url": map[string]interface{}{
							"type":        "string",
							"format":      "uri",
							"description": "Separate audio URL (if applicable)",
						},
						"ext": map[string]interface{}{
							"type":        "string",
							"description": "File extension (mp4, mp3, jpg, etc.)",
						},
						"width": map[string]interface{}{
							"type": "integer",
						},
						"height": map[string]interface{}{
							"type": "integer",
						},
						"file_size": map[string]interface{}{
							"type":        "integer",
							"format":      "int64",
							"description": "File size in bytes",
						},
						"filename": map[string]interface{}{
							"type":        "string",
							"description": "Generated filename",
						},
						"needs_merge": map[string]interface{}{
							"type":        "boolean",
							"description": "Whether video and audio need merging",
						},
					},
				},
				"Engagement": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"views": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
						"likes": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
						"comments": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
						"shares": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
					},
				},
				"DownloadRequest": map[string]interface{}{
					"type":     "object",
					"required": []string{"url"},
					"properties": map[string]interface{}{
						"url": map[string]interface{}{
							"type":        "string",
							"format":      "uri",
							"description": "URL to download",
						},
						"audio_url": map[string]interface{}{
							"type":        "string",
							"format":      "uri",
							"description": "Separate audio URL for merge",
						},
						"filename": map[string]interface{}{
							"type":        "string",
							"description": "Custom filename (optional)",
						},
						"concurrency": map[string]interface{}{
							"type":        "integer",
							"description": "Download concurrency (1-64)",
						},
						"audio_only": map[string]interface{}{
							"type":        "boolean",
							"description": "Extract audio only",
						},
						"format": map[string]interface{}{
							"type":        "string",
							"description": "Target format (mp3, m4a, opus, etc.)",
						},
						"author": map[string]interface{}{
							"type":        "string",
							"description": "Author name for smart filename",
						},
						"title": map[string]interface{}{
							"type":        "string",
							"description": "Title for smart filename",
						},
						"platform": map[string]interface{}{
							"type":        "string",
							"description": "Platform name for smart filename",
						},
						"post_id": map[string]interface{}{
							"type":        "string",
							"description": "Post ID for smart filename",
						},
						"ext": map[string]interface{}{
							"type":        "string",
							"description": "File extension for smart filename",
						},
					},
				},
				"DownloadStartResponse": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"ok": map[string]interface{}{
							"type": "boolean",
						},
						"data": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"task_id": map[string]interface{}{
									"type":        "string",
									"description": "Task ID for tracking",
								},
							},
						},
						"response_time_ms": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
					},
				},
				"DownloadStatusResponse": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"ok": map[string]interface{}{
							"type": "boolean",
						},
						"data": map[string]interface{}{
							"$ref": "#/components/schemas/DownloadTask",
						},
						"response_time_ms": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
					},
				},
				"DownloadTask": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"id": map[string]interface{}{
							"type": "string",
						},
						"status": map[string]interface{}{
							"type":        "string",
							"enum":        []string{"queued", "downloading", "assembling", "completed", "failed", "cancelled"},
							"description": "Task status",
						},
						"total_size": map[string]interface{}{
							"type":        "integer",
							"format":      "int64",
							"description": "Total file size in bytes",
						},
						"downloaded": map[string]interface{}{
							"type":        "integer",
							"format":      "int64",
							"description": "Bytes downloaded so far",
						},
						"chunks_total": map[string]interface{}{
							"type":        "integer",
							"description": "Total number of chunks",
						},
						"chunks_done": map[string]interface{}{
							"type":        "integer",
							"description": "Chunks completed",
						},
						"output_path": map[string]interface{}{
							"type":        "string",
							"description": "Output file path (when completed)",
						},
						"error": map[string]interface{}{
							"type":        "string",
							"description": "Error message (when failed)",
						},
						"created_at": map[string]interface{}{
							"type":   "string",
							"format": "date-time",
						},
					},
				},
				"DownloadCancelResponse": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"ok": map[string]interface{}{
							"type": "boolean",
						},
						"data": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"task_id": map[string]interface{}{
									"type": "string",
								},
								"status": map[string]interface{}{
									"type": "string",
								},
							},
						},
						"response_time_ms": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
					},
				},
				"MergeRequest": map[string]interface{}{
					"type":     "object",
					"required": []string{"video_url", "audio_url"},
					"properties": map[string]interface{}{
						"video_url": map[string]interface{}{
							"type":        "string",
							"format":      "uri",
							"description": "Video URL to download and merge",
						},
						"audio_url": map[string]interface{}{
							"type":        "string",
							"format":      "uri",
							"description": "Audio URL to download and merge",
						},
						"format": map[string]interface{}{
							"type":        "string",
							"description": "Output format (default: mp4)",
						},
						"filename": map[string]interface{}{
							"type":        "string",
							"description": "Custom output filename",
						},
					},
				},
				"ConvertRequest": map[string]interface{}{
					"type":     "object",
					"required": []string{"url", "format"},
					"properties": map[string]interface{}{
						"url": map[string]interface{}{
							"type":        "string",
							"format":      "uri",
							"description": "Source URL to convert",
						},
						"format": map[string]interface{}{
							"type":        "string",
							"description": "Target format (mp3, m4a, opus, webm, mp4)",
						},
						"audio_only": map[string]interface{}{
							"type":        "boolean",
							"description": "Extract audio only",
						},
						"filename": map[string]interface{}{
							"type":        "string",
							"description": "Custom output filename",
						},
					},
				},
				"MergeResponse": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"ok": map[string]interface{}{
							"type": "boolean",
						},
						"data": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"format": map[string]interface{}{
									"type": "string",
								},
								"size": map[string]interface{}{
									"type":   "integer",
									"format": "int64",
								},
							},
						},
						"response_time_ms": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
					},
				},
				"GenerateKeyRequest": map[string]interface{}{
					"type":     "object",
					"required": []string{"name"},
					"properties": map[string]interface{}{
						"name": map[string]interface{}{
							"type":        "string",
							"description": "API key name/description",
						},
					},
				},
				"GenerateKeyResponse": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"ok": map[string]interface{}{
							"type": "boolean",
						},
						"data": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"keyId": map[string]interface{}{
									"type": "string",
								},
								"apiKey": map[string]interface{}{
									"type":        "string",
									"description": "API key (returned only once)",
								},
								"name": map[string]interface{}{
									"type": "string",
								},
							},
						},
						"response_time_ms": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
					},
				},
				"ListKeysResponse": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"ok": map[string]interface{}{
							"type": "boolean",
						},
						"data": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"keys": map[string]interface{}{
									"type": "array",
									"items": map[string]interface{}{
										"$ref": "#/components/schemas/APIKeyInfo",
									},
								},
							},
						},
						"response_time_ms": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
					},
				},
				"APIKeyInfo": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"id": map[string]interface{}{
							"type": "string",
						},
						"name": map[string]interface{}{
							"type": "string",
						},
						"maskedKey": map[string]interface{}{
							"type":        "string",
							"description": "Masked API key (last 8 chars only)",
						},
						"plan": map[string]interface{}{
							"type": "string",
						},
						"quotaUsed": map[string]interface{}{
							"type": "integer",
						},
						"quotaMax": map[string]interface{}{
							"type": "integer",
						},
						"createdAt": map[string]interface{}{
							"type":   "string",
							"format": "date-time",
						},
						"lastUsedAt": map[string]interface{}{
							"type":   "string",
							"format": "date-time",
						},
						"revoked": map[string]interface{}{
							"type": "boolean",
						},
					},
				},
				"RevokeKeyResponse": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"ok": map[string]interface{}{
							"type": "boolean",
						},
						"data": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"status": map[string]interface{}{
									"type": "string",
								},
								"keyId": map[string]interface{}{
									"type": "string",
								},
							},
						},
						"response_time_ms": map[string]interface{}{
							"type":   "integer",
							"format": "int64",
						},
					},
				},
			},
		},
	}
}

// GenerateOpenAPISpec returns only the public discovery contract. Media and
// account routes are intentionally omitted because they are browser-only.
func GenerateOpenAPISpec() map[string]interface{} {
	spec := generateOpenAPISpec()
	paths, _ := spec["paths"].(map[string]interface{})
	for path := range paths {
		if path != "/health" && path != "/health/live" && path != "/health/ready" && path != "/v1/openapi.json" {
			delete(paths, path)
		}
	}
	return spec
}

// openAPIHandler serves the OpenAPI specification at GET /v1/openapi.json.
func openAPIHandler(w http.ResponseWriter, r *http.Request) {
	spec := GenerateOpenAPISpec()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	encoder.Encode(spec)
}
