package twitter

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sync"
	"time"

	"fetchmoona/internal/httpx"
)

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
func getGuestToken(ctx context.Context, client *httpx.Client) (string, error) {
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
func fetchGraphQL(ctx context.Context, client *httpx.Client, tweetID string) (string, error) {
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
