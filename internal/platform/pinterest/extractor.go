package pinterest

import (
	"context"
	"net/url"
	"regexp"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/httpx/cookie"
)

var urlPattern = regexp.MustCompile(`pin(?:terest)?\.(?:com|it)/(?:pin/)?([\w-]+)`)

// Extractor extracts media from Pinterest pins.
type Extractor struct {
	client *httpx.Client
}

// NewExtractor creates a Pinterest extractor. The cookie pool is unused.
func NewExtractor(client *httpx.Client, _ *cookie.Pool) *Extractor {
	return &Extractor{client: client}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "pinterest" }

// CanHandle reports whether the URL is a Pinterest URL.
func (e *Extractor) CanHandle(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "pinterest.com" ||
		strings.HasSuffix(host, ".pinterest.com") ||
		strings.HasSuffix(host, "pinterest.co.uk") ||
		host == "pin.it" ||
		strings.Contains(host, ".pinterest.")
}

// Extract fetches and parses the Pinterest pin page.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*extract.Result, error) {
	body, finalURL, err := e.client.Get(rawURL).
		Header("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8").
		FetchHTML(ctx)
	if err != nil {
		return nil, extract.Upstream("pinterest fetch failed", err)
	}

	result, err := parsePinterest(body)
	if err != nil {
		return nil, err
	}

	if result.PostID == "" {
		if m := rePinID.FindStringSubmatch(finalURL); len(m) >= 2 {
			result.PostID = m[1]
		}
	}
	return result, nil
}
