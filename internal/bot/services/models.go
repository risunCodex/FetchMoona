package services

import (
	"encoding/json"
	"strings"
)

type ResponseError struct {
	Kind    string `json:"kind"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type ExtractResponse struct {
	Success bool          `json:"success"`
	Data    *Media        `json:"data"`
	Error   ResponseError `json:"error"`
}

func (e *ResponseError) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*e = ResponseError{}
		return nil
	}

	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		*e = ResponseError{Message: strings.TrimSpace(str)}
		return nil
	}

	type alias ResponseError
	var parsed alias
	if err := json.Unmarshal(data, &parsed); err == nil {
		*e = ResponseError{
			Kind:    strings.TrimSpace(parsed.Kind),
			Code:    strings.TrimSpace(parsed.Code),
			Message: strings.TrimSpace(parsed.Message),
		}
		return nil
	}

	*e = ResponseError{}
	return nil
}

func (e ResponseError) String() string {
	switch {
	case strings.TrimSpace(e.Message) != "":
		return strings.TrimSpace(e.Message)
	case strings.TrimSpace(e.Code) != "":
		return strings.TrimSpace(e.Code)
	case strings.TrimSpace(e.Kind) != "":
		return strings.TrimSpace(e.Kind)
	default:
		return "extract request failed"
	}
}

type flexibleText string

func (f *flexibleText) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = ""
		return nil
	}

	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		*f = flexibleText(strings.TrimSpace(str))
		return nil
	}

	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err == nil {
		for _, key := range []string{"username", "screen_name", "handle", "name", "title", "display_name", "full_name"} {
			if value, ok := obj[key].(string); ok && strings.TrimSpace(value) != "" {
				*f = flexibleText(strings.TrimSpace(value))
				return nil
			}
		}
		*f = ""
		return nil
	}

	*f = ""
	return nil
}

type Media struct {
	Title          string       `json:"title"`
	Platform       string       `json:"platform"`
	ExtractProfile string       `json:"extract_profile"`
	Filename       string       `json:"filename"`
	ThumbnailURL   string       `json:"thumbnail_url"`
	Author         flexibleText `json:"author"`
	Username       flexibleText `json:"username"`
	Uploader       flexibleText `json:"uploader"`
	Channel        flexibleText `json:"channel"`
	Duration       int          `json:"duration"`
	Formats        []Format     `json:"formats"`
	Items          []Item       `json:"media"`
}

type Item struct {
	ThumbnailURL string   `json:"thumbnail_url"`
	Sources      []Format `json:"sources"`
}

type Format struct {
	Quality       string `json:"quality"`
	URL           string `json:"url"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	Size          int64  `json:"size"`
	FileSizeBytes int64  `json:"file_size_bytes"`
	MIMEType      string `json:"mime_type"`
}

type PreparedDownload struct {
	FilePath    string
	FileName    string
	ContentType string
	Title       string
	Platform    string
	SourceURL   string
	Quality     string
	SizeBytes   int64
	LimitBytes  int64
	FallbackURL string
	Estimated   bool
}

type PreparedAlbum struct {
	Items       []*PreparedDownload
	TotalBytes  int64
	LimitBytes  int64
	FallbackURL string
}

type SendPolicyDecision struct {
	AllowUpload bool
	SizeBytes   int64
	LimitBytes  int64
}

var genericTelegramPlatformWhitelist = map[string]struct{}{
	"pinterest":  {},
	"soundcloud": {},
}
