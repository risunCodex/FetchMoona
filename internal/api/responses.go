package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"fetchmoona/internal/api/middleware"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/storage"
)

type successEnvelope struct {
	Success        bool  `json:"success"`
	ResponseTimeMS int64 `json:"response_time_ms"`
	Data           any   `json:"data"`
}

type errorEnvelope struct {
	Success        bool  `json:"success"`
	ResponseTimeMS int64 `json:"response_time_ms"`
	Error          struct {
		Kind      string `json:"kind,omitempty"`
		Code      string `json:"code"`
		Message   string `json:"message"`
		Retryable bool   `json:"retryable,omitempty"`
		RequestID string `json:"request_id,omitempty"`
	} `json:"error"`
}

type extractResponseData struct {
	URL            string             `json:"url"`
	Platform       string             `json:"platform"`
	ExtractProfile string             `json:"extract_profile,omitempty"`
	ContentType    string             `json:"content_type"`
	Title          string             `json:"title,omitempty"`
	Author         extract.Author     `json:"author,omitempty"`
	Engagement     extract.Engagement `json:"engagement,omitempty"`
	Filename       string             `json:"filename,omitempty"`
	ThumbnailURL   string             `json:"thumbnail_url,omitempty"`
	Visibility     string             `json:"visibility,omitempty"`
	FileSizeBytes  int64              `json:"file_size_bytes,omitempty"`
	Media          []mediaItemResp    `json:"media"`
}

type mediaItemResp struct {
	Index         int           `json:"index"`
	Type          string        `json:"type"`
	Filename      string        `json:"filename,omitempty"`
	ThumbnailURL  string        `json:"thumbnail_url,omitempty"`
	FileSizeBytes int64         `json:"file_size_bytes,omitempty"`
	Sources       []sourceResp  `json:"sources"`
}

type sourceResp struct {
	Quality       string                `json:"quality,omitempty"`
	URL           string                `json:"url"`
	Referer       string                `json:"referer,omitempty"`
	Origin        string                `json:"origin,omitempty"`
	MIMEType      string                `json:"mime_type,omitempty"`
	FileSizeBytes int64                 `json:"file_size_bytes,omitempty"`
	StreamProfile extract.StreamProfile `json:"stream_profile,omitempty"`
	IsProgressive bool                  `json:"is_progressive"`
	NeedsMerge    bool                  `json:"needs_merge"`
}

type jobResponseData struct {
	ID              string            `json:"id"`
	Type            string            `json:"type"`
	State           string            `json:"state"`
	Message         string            `json:"message,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
	SelectedFormats []string          `json:"selected_formats,omitempty"`
	Artifact        *storage.Artifact `json:"artifact,omitempty"`
	Error           *storage.JobError `json:"error,omitempty"`
	StatusURL       string            `json:"status_url"`
	ArtifactURL     string            `json:"artifact_url"`
}

func writeSuccess(w http.ResponseWriter, r *http.Request, status int, data any) {
	writeJSON(w, status, successEnvelope{Success: true, ResponseTimeMS: responseTimeMS(r), Data: data})
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var payload errorEnvelope
	payload.Success = false
	payload.ResponseTimeMS = responseTimeMS(r)
	if appErr := extract.AsAppError(err); appErr != nil && appErr.Kind != "" {
		payload.Error.Kind = string(appErr.Kind)
		payload.Error.Code = appErr.CodeValue()
		payload.Error.Retryable = appErr.Retryable
	} else {
		payload.Error.Kind = string(extract.KindInternal)
		payload.Error.Code = string(extract.KindInternal)
	}
	payload.Error.Message = extract.SafeMessage(err)
	if r != nil {
		payload.Error.RequestID = middleware.FromContext(r.Context())
	}
	writeJSON(w, statusFromError(err), payload)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func responseTimeMS(r *http.Request) int64 {
	if r == nil {
		return 0
	}
	startedAt := middleware.StartedAtFromContext(r.Context())
	if startedAt.IsZero() {
		return 0
	}
	return time.Since(startedAt).Milliseconds()
}

func buildExtractResponse(result *extract.Result) extractResponseData {
	if result == nil {
		return extractResponseData{}
	}
	out := extractResponseData{
		URL:            strings.TrimSpace(result.SourceURL),
		Platform:       strings.TrimSpace(result.Platform),
		ExtractProfile: strings.TrimSpace(result.ExtractProfile),
		ContentType:    strings.TrimSpace(result.ContentType),
		Title:          strings.TrimSpace(result.Title),
		Author:         result.Author,
		Engagement:     result.Engagement,
		Filename:       strings.TrimSpace(result.Filename),
		ThumbnailURL:   primaryThumbnailURL(result),
		Visibility:     strings.TrimSpace(result.Visibility),
		FileSizeBytes:  result.FileSizeBytes,
	}
	out.Media = filterAndMapMedia(result.Media)
	return out
}

func primaryThumbnailURL(result *extract.Result) string {
	if result == nil {
		return ""
	}
	for _, item := range result.Media {
		if strings.TrimSpace(item.ThumbnailURL) != "" {
			return strings.TrimSpace(item.ThumbnailURL)
		}
	}
	return ""
}

func filterAndMapMedia(items []extract.MediaItem) []mediaItemResp {
	filtered := make([]mediaItemResp, 0, len(items))
	for _, item := range items {
		sources := make([]sourceResp, 0, len(item.Sources))
		itemTotal := int64(0)
		for _, source := range item.Sources {
			if source.FileSizeBytes <= 0 {
				continue
			}
			sources = append(sources, sourceResp{
				Quality:       source.Quality,
				URL:           source.URL,
				Referer:       source.Referer,
				Origin:        source.Origin,
				MIMEType:      source.MIMEType,
				FileSizeBytes: source.FileSizeBytes,
				StreamProfile: source.StreamProfile,
				IsProgressive: source.IsProgressive,
				NeedsMerge:    source.NeedsProxy || (source.HasVideo && !source.HasAudio), // Simplified needsMerge logic for response
			})
			itemTotal += source.FileSizeBytes
		}
		if len(sources) == 0 {
			continue
		}
		filtered = append(filtered, mediaItemResp{
			Index:         item.Index,
			Type:          item.Type,
			Filename:      item.Filename,
			ThumbnailURL:  item.ThumbnailURL,
			FileSizeBytes: itemTotal,
			Sources:       sources,
		})
	}
	return filtered
}
