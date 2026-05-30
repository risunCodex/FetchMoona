package tiktok

import (
	"context"
	"net/url"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/httpx/cookie"
)

const tikwmAPI = "https://www.tikwm.com/api/"

// Extractor extracts media from TikTok videos and slideshows.
type Extractor struct {
	client *httpx.Client
}

// NewExtractor creates a TikTok extractor. The cookie pool is unused (public API).
func NewExtractor(client *httpx.Client, _ *cookie.Pool) *Extractor {
	return &Extractor{client: client}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "tiktok" }

// CanHandle reports whether the URL is a TikTok URL.
func (e *Extractor) CanHandle(rawURL string) bool {
	return strings.Contains(rawURL, "tiktok.com")
}

// Extract fetches media metadata via the tikwm.com API.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*extract.Result, error) {
	form := url.Values{}
	form.Set("url", rawURL)
	form.Set("hd", "1")

	body, err := e.client.Post(tikwmAPI).
		ContentType("application/x-www-form-urlencoded").
		Body(strings.NewReader(form.Encode())).
		FetchJSON(ctx)
	if err != nil {
		return nil, extract.Upstream("tikwm request failed", err)
	}

	return parseTikwm(body)
}
