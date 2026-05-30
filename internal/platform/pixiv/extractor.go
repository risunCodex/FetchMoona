package pixiv

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/httpx/cookie"
)

const referer = "https://www.pixiv.net/"

var urlPattern = regexp.MustCompile(`pixiv\.net/(?:en/)?artworks/(\d+)`)

// Extractor extracts images from Pixiv artworks via the public AJAX API.
type Extractor struct {
	client *httpx.Client
}

// NewExtractor creates a Pixiv extractor. The cookie pool is unused (public API).
func NewExtractor(client *httpx.Client, _ *cookie.Pool) *Extractor {
	return &Extractor{client: client}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "pixiv" }

// CanHandle reports whether the URL is a Pixiv artwork URL.
func (e *Extractor) CanHandle(rawURL string) bool {
	return urlPattern.MatchString(rawURL)
}

// Extract fetches illust metadata and page image URLs.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*extract.Result, error) {
	matches := urlPattern.FindStringSubmatch(rawURL)
	if len(matches) < 2 {
		return nil, extract.BadRequest("invalid pixiv URL")
	}
	illustID := matches[1]

	// Fetch illust metadata.
	metaURL := fmt.Sprintf("https://www.pixiv.net/ajax/illust/%s", illustID)
	metaBody, err := e.client.Get(metaURL).
		Referer(referer).
		Header("Accept", "application/json").
		Header("x-user-id", "0").
		FetchJSON(ctx)
	if err != nil {
		return nil, extract.Upstream("pixiv illust request failed", err)
	}
	if strings.Contains(metaBody, `"error":true`) {
		return nil, extract.AuthRequired()
	}

	result := parseIllustMeta(metaBody)
	if result.PostID == "" {
		result.PostID = illustID
	}

	// Fetch original page URLs.
	pagesURL := fmt.Sprintf("https://www.pixiv.net/ajax/illust/%s/pages", illustID)
	pagesBody, err := e.client.Get(pagesURL).
		Referer(referer).
		Header("Accept", "application/json").
		Header("x-user-id", "0").
		FetchJSON(ctx)
	if err != nil {
		return nil, extract.Upstream("pixiv pages request failed", err)
	}

	thumbnail, media := parsePages(pagesBody)
	if len(media) == 0 {
		return nil, extract.NoMedia()
	}
	result.Media = media
	if len(media) > 1 {
		result.ContentType = "carousel"
	}
	result.Thumbnail = thumbnail
	return result, nil
}
