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
	Source struct {
		URL            string `json:"url"`
		Platform       string `json:"platform"`
		ExtractProfile string `json:"extract_profile,omitempty"`
		ContentType    string `json:"content_type"`
	} `json:"source"`
	Metadata struct {
		Title        string             `json:"title,omitempty"`
		Author       extract.Author     `json:"author,omitempty"`
		Engagement   extract.Engagement `json:"engagement,omitempty"`
		Filename     string             `json:"filename,omitempty"`
		ThumbnailURL string             `json:"thumbnail_url,omitempty"`
		Visibility   string             `json:"visibility,omitempty"`
	} `json:"metadata"`
	Media []extract.MediaItem `json:"media"`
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
	var out extractResponseData
	if result == nil {
		return out
	}
	out.Source.URL = strings.TrimSpace(result.SourceURL)
	out.Source.Platform = strings.TrimSpace(result.Platform)
	out.Source.ExtractProfile = strings.TrimSpace(result.ExtractProfile)
	out.Source.ContentType = strings.TrimSpace(result.ContentType)
	out.Metadata.Title = strings.TrimSpace(result.Title)
	out.Metadata.Author = result.Author
	out.Metadata.Engagement = result.Engagement
	out.Metadata.Filename = strings.TrimSpace(result.Filename)
	out.Metadata.ThumbnailURL = primaryThumbnailURL(result)
	out.Metadata.Visibility = strings.TrimSpace(result.Visibility)
	out.Media = result.Media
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
