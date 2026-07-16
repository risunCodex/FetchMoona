package twitter

import (
	"context"
	"errors"
	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"
)

const fxTwitterAPI = "https://api.fxtwitter.com"

var (
	statusPattern = regexp.MustCompile(`(?:twitter\.com|x\.com)/\w+/status/(\d+)`)
	userPattern   = regexp.MustCompile(`(?:twitter\.com|x\.com)/(\w+)/status/`)
)

// Extractor extracts media from Twitter/X posts.
type Extractor struct {
	client *browser.Client
	pool   *browser.Pool
}

// NewExtractor creates a Twitter extractor.
func NewExtractor(client *browser.Client, pool *browser.Pool) *Extractor {
	return &Extractor{client: client, pool: pool}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "twitter" }

// CanHandle reports whether the URL is a Twitter/X status URL.
func (e *Extractor) CanHandle(url string) bool {
	return statusPattern.MatchString(url)
}

// extractResult bundles an extraction result with its error for channel passing.
type extractResult struct {
	result *downloader.Result
	err    error
	source string
}

// Extract fetches media via GraphQL and FxTwitter in parallel, returning the
// first successful result. This reduces latency by ~200ms compared to sequential
// fallback since both API calls are independent.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*downloader.Result, error) {
	matches := statusPattern.FindStringSubmatch(rawURL)
	if len(matches) < 2 {
		return nil, downloader.BadRequest("invalid twitter URL")
	}
	tweetID := matches[1]

	// Determine the FxTwitter user segment for the fallback path.
	user := "i"
	if um := userPattern.FindStringSubmatch(rawURL); len(um) >= 2 {
		user = um[1]
	}
	fxURL := fmt.Sprintf("%s/%s/status/%s", fxTwitterAPI, user, tweetID)

	// Create a cancellable context with an overall timeout so that neither
	// goroutine can block indefinitely.
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	ch := make(chan extractResult, 2)

	// Primary extractor: GraphQL guest token.
	go func() {
		body, err := fetchGraphQL(ctx, e.client, tweetID)
		if err != nil {
			ch <- extractResult{nil, err, "graphql"}
			return
		}
		result, err := parseGraphQL(body)
		if err != nil || len(result.Media) == 0 {
			if err == nil {
				err = downloader.NoMedia()
			}
			ch <- extractResult{nil, err, "graphql"}
			return
		}
		result.PostID = tweetID
		ch <- extractResult{result, nil, "graphql"}
	}()

	// Fallback extractor: FxTwitter (handles NSFW/age-gated content).
	go func() {
		fxBody, err := e.client.Get(fxURL).FetchJSON(ctx)
		if err != nil {
			ch <- extractResult{nil, downloader.Upstream("fxtwitter request failed", err), "fxtwitter"}
			return
		}
		result, err := parseFxTwitter(fxBody)
		if err != nil {
			ch <- extractResult{nil, err, "fxtwitter"}
			return
		}
		result.PostID = tweetID
		ch <- extractResult{result, nil, "fxtwitter"}
	}()

	// Collect results: return the first success, or the last error if both fail.
	var lastErr error
	for i := 0; i < 2; i++ {
		r := <-ch
		if r.err == nil {
			// Success - cancel the other goroutine and return immediately.
			cancel()
			slog.Debug("twitter: parallel extraction succeeded", "source", r.source)
			return r.result, nil
		}
		lastErr = errors.Join(lastErr, r.err)
		slog.Debug("twitter: extractor failed", "source", r.source, "error", r.err)
	}

	return nil, fmt.Errorf("all twitter extractors failed: %w", lastErr)
}

var bearerToken = envOr("TWITTER_BEARER_TOKEN", "AAAAAAAAAAAAAAAAAAAAANRILgAAAAAAnNwIzUejRCOuH5E6I8xnZz4puTs%3D1Zv7ttfk8LF81IUq16cHjhLTvJu4FA33AGWjCpTnA")

const (
	guestActivateURL = "https://api.twitter.com/1.1/guest/activate.json"
	graphqlBase      = "https://twitter.com/i/api/graphql/f2sagi1jweVHFkTUIHzmMQ/TweetResultByRestId"
	tokenTTL         = 3 * time.Hour
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

var guestTokenPattern = regexp.MustCompile(`"guest_token"\s*:\s*"(\d+)"`)

// tokenCache holds the guest token with a TTL.
type tokenCache struct {
	mu        sync.Mutex
	token     string
	fetchedAt time.Time
}

var cache = &tokenCache{}

// getGuestToken returns a cached guest token or activates a new one.
// Uses a single Mutex to prevent thundering herd — only one goroutine refreshes at a time.
func getGuestToken(ctx context.Context, client *browser.Client) (string, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()

	if cache.token != "" && time.Since(cache.fetchedAt) < tokenTTL {
		return cache.token, nil
	}

	body, err := client.Post(guestActivateURL).
		Header("Authorization", "Bearer "+bearerToken).
		FetchJSON(ctx)
	if err != nil {
		return "", fmt.Errorf("guest activate failed: %w", err)
	}

	matches := guestTokenPattern.FindStringSubmatch(body)
	if len(matches) < 2 {
		return "", fmt.Errorf("twitter: guest token not found in activation response, API may be rate-limited")
	}

	cache.token = matches[1]
	cache.fetchedAt = time.Now()
	return cache.token, nil
}

const graphqlFeatures = `{"creator_subscriptions_tweet_preview_api_enabled":true,"premium_content_api_read_enabled":false,"communities_web_enable_tweet_community_results_enabled":true,"c9s_tweet_anatomy_moderator_badge_enabled":true,"articles_preview_enabled":true,"responsive_web_edit_tweet_api_enabled":true,"graphql_is_translatable_rweb_tweet_is_translatable_enabled":true,"view_counts_everywhere_api_enabled":true,"longform_notetweets_consumption_enabled":true,"responsive_web_twitter_article_tweet_consumption_enabled":true,"tweet_awards_web_tipping_enabled":false,"creator_subscriptions_quote_tweet_preview_enabled":false,"freedom_of_speech_not_reach_fetch_enabled":true,"standardized_nudges_misinfo":true,"tweet_with_visibility_results_prefer_gql_limited_actions_policy_enabled":true,"rweb_video_timestamps_enabled":true,"longform_notetweets_rich_text_read_enabled":true,"longform_notetweets_inline_media_enabled":true,"rweb_tipjar_consumption_enabled":true,"responsive_web_graphql_exclude_directive_enabled":true,"verified_phone_label_enabled":false,"responsive_web_graphql_skip_user_profile_image_extensions_enabled":false,"responsive_web_graphql_timeline_navigation_enabled":true,"responsive_web_enhance_cards_enabled":false}`

// fetchGraphQL fetches the raw GraphQL JSON for a tweet ID.
func fetchGraphQL(ctx context.Context, client *browser.Client, tweetID string) (string, error) {
	token, err := getGuestToken(ctx, client)
	if err != nil {
		return "", err
	}

	variables := fmt.Sprintf(`{"tweetId":"%s","withCommunity":false,"includePromotedContent":false,"withVoice":false}`, tweetID)

	q := url.Values{}
	q.Set("variables", variables)
	q.Set("features", graphqlFeatures)
	reqURL := graphqlBase + "?" + q.Encode()

	body, err := client.Get(reqURL).
		Header("Authorization", "Bearer "+bearerToken).
		Header("x-guest-token", token).
		Header("x-twitter-active-user", "yes").
		Header("Content-Type", "application/json").
		FetchJSON(ctx)
	if err != nil {
		return "", fmt.Errorf("graphql request failed: %w", err)
	}

	return body, nil
}

var (
	reFxText    = regexp.MustCompile(`"text"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reFxName    = regexp.MustCompile(`"name"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reFxScreen  = regexp.MustCompile(`"screen_name"\s*:\s*"([^"]*)"`)
	reFxVideo   = regexp.MustCompile(`"url"\s*:\s*"(https:\\?/\\?/video\.twimg\.com[^"]*)"`)
	reFxPhoto   = regexp.MustCompile(`"url"\s*:\s*"(https:\\?/\\?/pbs\.twimg\.com\\?/media\\?/[^"]*)"`)
	reFxLikes   = regexp.MustCompile(`"likes"\s*:\s*(\d+)`)
	reFxRTs     = regexp.MustCompile(`"retweets"\s*:\s*(\d+)`)
	reFxReplies = regexp.MustCompile(`"replies"\s*:\s*(\d+)`)
	reFxViews   = regexp.MustCompile(`"views"\s*:\s*(\d+)`)
	reFxAuthID  = regexp.MustCompile(`(?s)"author"\s*:\s*\{[^}]*?"id"\s*:\s*"(\d+)"`)
)

// parseFxTwitter extracts media from an FxTwitter API JSON response.
func parseFxTwitter(body string) (*downloader.Result, error) {
	result := &downloader.Result{Platform: "twitter", Media: []downloader.MediaItem{}}

	if m := reFxText.FindStringSubmatch(body); len(m) >= 2 {
		result.Title = downloader.UnescapeJSON(m[1])
	}
	if m := reFxName.FindStringSubmatch(body); len(m) >= 2 {
		result.Author = downloader.UnescapeJSON(m[1])
	}
	if m := reFxScreen.FindStringSubmatch(body); len(m) >= 2 && result.Author == "" {
		result.Author = m[1]
	}
	if m := reFxAuthID.FindStringSubmatch(body); len(m) >= 2 {
		result.AuthorID = m[1]
	}

	// Videos take priority
	videos := downloader.Dedupe(reFxVideo.FindAllStringSubmatch(body, -1))
	for _, v := range videos {
		u := downloader.UnescapeJSON(v)
		item := downloader.MediaItem{URL: u, Ext: "mp4"}
		if dims := reVidDims.FindStringSubmatch(u); len(dims) >= 3 {
			item.Width, _ = strconv.Atoi(dims[1])
			item.Height, _ = strconv.Atoi(dims[2])
			item.Quality = downloader.QualityLabel(item.Width, item.Height, true)
		} else {
			item.Quality = downloader.QualityFromURL(u)
			if item.Quality == "" {
				item.Quality = "best"
			}
		}
		result.Media = append(result.Media, item)
	}
	if len(result.Media) > 0 {
		result.ContentType = "video"
		// Set thumbnail from first photo URL if available
		if photos := downloader.Dedupe(reFxPhoto.FindAllStringSubmatch(body, -1)); len(photos) > 0 {
			result.Thumbnail = downloader.UnescapeJSON(photos[0])
		}
	} else {
		photos := downloader.Dedupe(reFxPhoto.FindAllStringSubmatch(body, -1))
		for _, p := range photos {
			u := downloader.UnescapeJSON(p)
			result.Media = append(result.Media, downloader.MediaItem{
				Quality: "original",
				URL:     u,
				Ext:     downloader.ExtOrDefault(u, "jpg"),
			})
		}
		if len(result.Media) > 0 {
			result.ContentType = "image"
		}
	}

	if m := reFxViews.FindStringSubmatch(body); len(m) >= 2 {
		if v, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			result.Engagement.Views = downloader.Int64Ptr(v)
		}
	}
	result.Engagement.Likes = downloader.ParseRegexInt64(reFxLikes, body)
	result.Engagement.Comments = downloader.ParseRegexInt64(reFxReplies, body)
	result.Engagement.Shares = downloader.ParseRegexInt64(reFxRTs, body)

	if len(result.Media) == 0 {
		return nil, downloader.NoMedia()
	}
	return result, nil
}
