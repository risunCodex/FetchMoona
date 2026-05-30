package extract

import (
	"context"
	"regexp"
	"strconv"
)

// Extract profile constants.
const (
	ProfileNative   = "risuncode.native"
	ProfileExternal = "external.dlp"
)

// Result holds extracted media metadata from a platform
type Result struct {
	Platform       string      `json:"platform"`
	ContentType    string      `json:"type"`
	ExtractProfile string      `json:"extract_profile"`
	PostID         string      `json:"post_id,omitempty"`
	AuthorID       string      `json:"author_id,omitempty"`
	Title          string      `json:"title,omitempty"`
	Author         string      `json:"author,omitempty"`
	Thumbnail      string      `json:"thumbnail,omitempty"`
	Duration       float64     `json:"duration,omitempty"`
	Media          []MediaItem `json:"media"`
	Engagement     Engagement  `json:"stats,omitempty"`
}

// MediaItem represents a single downloadable media file
type MediaItem struct {
	Quality    string `json:"quality"`
	URL        string `json:"url"`
	AudioURL   string `json:"audio_url,omitempty"`
	Ext        string `json:"ext"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	FileSize   int64  `json:"file_size,omitempty"`
	Filename   string `json:"filename,omitempty"`
	NeedsMerge bool   `json:"needs_merge,omitempty"`
}

// Engagement holds social stats
type Engagement struct {
	Views    *int64 `json:"views,omitempty"`
	Likes    *int64 `json:"likes,omitempty"`
	Comments *int64 `json:"comments,omitempty"`
	Shares   *int64 `json:"shares,omitempty"`
}

// Extractor is the interface all platform extractors must implement
type Extractor interface {
	Platform() string
	CanHandle(url string) bool
	Extract(ctx context.Context, url string) (*Result, error)
}

// Int64Ptr is a helper to create *int64 from int64
func Int64Ptr(v int64) *int64 {
	return &v
}

// ParseRegexInt64 extracts the first capture group as *int64, or nil if not found/invalid.
func ParseRegexInt64(re *regexp.Regexp, body string) *int64 {
	if m := re.FindStringSubmatch(body); len(m) >= 2 {
		if v, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			return Int64Ptr(v)
		}
	}
	return nil
}
