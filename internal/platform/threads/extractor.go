package threads

import (
	"context"
	"net/url"
	"regexp"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/httpx/cookie"
)

// fetchProfiles defines multiple request profiles to try.
// Some Threads pages return more media with specific User-Agent/Referer combos.
var fetchProfiles = []map[string]string{
	{
		"Accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language":           "en-US,en;q=0.9",
		"Cache-Control":             "no-cache",
		"Pragma":                    "no-cache",
		"Upgrade-Insecure-Requests": "1",
		"Referer":                   "https://www.facebook.com/",
	},
	{
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "en-US,en;q=0.9",
		"Cache-Control":   "no-cache",
		"Pragma":          "no-cache",
		"Referer":         "https://www.facebook.com/",
		"User-Agent":      "facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)",
	},
}

var threadsURLPattern = regexp.MustCompile(`threads\.(?:net|com)/(?:@[\w.]+/post/|t/)([\w-]+)`)

// Extractor extracts media from Threads posts using multiple fetch profiles.
type Extractor struct {
	client *httpx.Client
}

// NewExtractor creates a Threads extractor. The cookie pool is unused.
func NewExtractor(client *httpx.Client, _ *cookie.Pool) *Extractor {
	return &Extractor{client: client}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "threads" }

// CanHandle reports whether the URL is a Threads URL.
func (e *Extractor) CanHandle(rawURL string) bool {
	return strings.Contains(rawURL, "threads.net") || strings.Contains(rawURL, "threads.com")
}

// Extract fetches the Threads page with multiple profiles, picks the one with
// the most media, then parses metadata and engagement.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*extract.Result, error) {
	normalizedURL := normalizeURL(rawURL)

	var (
		bestBody     string
		bestMeta     map[string]string
		bestVideos   []string
		bestImages   []string
		bestLikes    int64
		bestComments int64
		bestShares   int64
		bestViews    int64
		resolvedURL  = normalizedURL
		lastErr      error
	)

	for _, headers := range fetchProfiles {
		req := e.client.Get(normalizedURL)
		for k, v := range headers {
			req = req.Header(k, v)
		}

		body, finalURL, err := req.FetchHTML(ctx)
		if err != nil {
			lastErr = err
			continue
		}

		meta := parseMetaProperties(body)
		videos, images := collectMediaURLs(body, meta)
		likes, comments, shares, views := parseEngagement(body)

		// Keep the profile that yields the most media
		if len(videos)+len(images) > len(bestVideos)+len(bestImages) {
			bestBody = body
			bestMeta = meta
			bestVideos = videos
			bestImages = images
			bestLikes = likes
			bestComments = comments
			bestShares = shares
			bestViews = views
			resolvedURL = finalURL
		}

		// If we found media, stop trying more profiles
		if len(videos)+len(images) > 0 {
			break
		}
	}

	if bestBody == "" {
		return nil, extract.Upstream("threads: all fetch profiles failed", lastErr)
	}
	if len(bestVideos) == 0 && len(bestImages) == 0 {
		return nil, extract.NoMedia()
	}

	result := buildResult(rawURL, bestMeta, bestVideos, bestImages, bestLikes, bestComments, bestShares, bestViews, resolvedURL)

	// Fallback post ID from original URL if not found in resolved
	if result.PostID == "" {
		if m := threadsURLPattern.FindStringSubmatch(rawURL); len(m) >= 2 {
			result.PostID = m[1]
		}
	}

	return result, nil
}

// normalizeURL ensures the URL uses https and www.threads.net host.
func normalizeURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return rawURL
	}
	if u.Scheme == "" {
		u.Scheme = "https"
	}
	host := strings.ToLower(u.Host)
	if host == "" || host == "threads.com" || host == "www.threads.com" {
		u.Host = "www.threads.net"
	}
	return u.String()
}
