package facebook

import (
	"context"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/httpx/cookie"
)

// Extractor extracts media from Facebook videos, reels, photos, and stories.
type Extractor struct {
	client *httpx.Client
	pool   *cookie.Pool
}

// NewExtractor creates a Facebook extractor with optional cookie support.
func NewExtractor(client *httpx.Client, pool *cookie.Pool) *Extractor {
	return &Extractor{client: client, pool: pool}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "facebook" }

// CanHandle reports whether the URL is a Facebook URL.
func (e *Extractor) CanHandle(rawURL string) bool {
	return strings.Contains(rawURL, "facebook.com") ||
		strings.Contains(rawURL, "fb.watch") ||
		strings.Contains(rawURL, "fb.com")
}

// Extract fetches and parses a Facebook page, falling back to cookie auth when
// the public page is gated by login, age, or sensitive-content interstitials.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*extract.Result, error) {
	// Attempt 1: public fetch (no cookie).
	body, _, err := e.fetch(ctx, rawURL, "")
	if err != nil {
		return nil, extract.Upstream("facebook fetch failed", err)
	}

	issue := detectAccessIssue(body)
	if issue == accessOK {
		if result, perr := parse(body, rawURL); perr == nil {
			return result, nil
		}
	}

	if issue == accessUnavailable {
		return nil, extract.NoMedia()
	}

	// Attempt 2: retry with a cookie from the pool.
	if issue.isRetryableWithCookie() && e.pool != nil {
		if acc, ok := e.pool.Get("facebook.com"); ok {
			cbody, _, cerr := e.fetch(ctx, rawURL, acc.RawHeader)
			if cerr == nil {
				if result, perr := parse(cbody, rawURL); perr == nil {
					e.pool.RecordSuccess(acc.ID)
					return result, nil
				}
			}
			e.pool.RecordFailure(acc.ID)
		}
		return nil, extract.AuthRequired()
	}

	// Last resort: parse whatever we have (public media may still be present).
	if result, perr := parse(body, rawURL); perr == nil {
		return result, nil
	}
	if issue.isRetryableWithCookie() {
		return nil, extract.AuthRequired()
	}
	return nil, extract.NoMedia()
}

// fetch performs a single page fetch with browser-like headers, returning the
// body and the final URL after redirects.
func (e *Extractor) fetch(ctx context.Context, rawURL, rawCookie string) (string, string, error) {
	req := e.client.Get(rawURL).
		Header("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8").
		Header("Sec-Fetch-Mode", "navigate").
		Header("Sec-Fetch-Dest", "document")
	if rawCookie != "" {
		req = req.Cookie(rawCookie)
	}
	return req.FetchHTML(ctx)
}
