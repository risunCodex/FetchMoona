package twitter

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/httpx/cookie"
)

const fxTwitterAPI = "https://api.fxtwitter.com"

var (
	statusPattern = regexp.MustCompile(`(?:twitter\.com|x\.com)/(?:\w+)/status/(\d+)`)
	userPattern   = regexp.MustCompile(`(?:twitter\.com|x\.com)/(\w+)/status/`)
)

// Extractor extracts media from Twitter/X posts.
type Extractor struct {
	client *httpx.Client
	pool   *cookie.Pool
}

// NewExtractor creates a Twitter extractor.
func NewExtractor(client *httpx.Client, pool *cookie.Pool) *Extractor {
	return &Extractor{client: client, pool: pool}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "twitter" }

// CanHandle reports whether the URL is a Twitter/X status URL.
func (e *Extractor) CanHandle(url string) bool {
	return statusPattern.MatchString(url)
}

// Extract fetches media via GraphQL with an FxTwitter fallback.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*extract.Result, error) {
	matches := statusPattern.FindStringSubmatch(rawURL)
	if len(matches) < 2 {
		return nil, extract.BadRequest("invalid twitter URL")
	}
	tweetID := matches[1]

	// Primary path: GraphQL guest token.
	if body, err := fetchGraphQL(ctx, e.client, tweetID); err == nil {
		if result, perr := parseGraphQL(body); perr == nil && len(result.Media) > 0 {
			result.PostID = tweetID
			return result, nil
		}
	} else {
		slog.Debug("twitter: graphql failed, trying fxtwitter", "error", err)
	}

	// Fallback path: FxTwitter (handles NSFW/age-gated content).
	user := "i"
	if um := userPattern.FindStringSubmatch(rawURL); len(um) >= 2 {
		user = um[1]
	}
	fxURL := fmt.Sprintf("%s/%s/status/%s", fxTwitterAPI, user, tweetID)
	fxBody, err := e.client.Get(fxURL).FetchJSON(ctx)
	if err != nil {
		return nil, extract.Upstream("fxtwitter request failed", err)
	}
	result, err := parseFxTwitter(fxBody)
	if err != nil {
		return nil, err
	}
	result.PostID = tweetID
	return result, nil
}
