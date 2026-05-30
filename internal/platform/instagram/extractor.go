package instagram

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/url"
	"regexp"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/httpx/cookie"
)

const (
	graphQLAPI    = "https://www.instagram.com/graphql/query"
	graphQLDocID  = "8845758582119845"
	internalAPI   = "https://i.instagram.com/api/v1"
	igAppID       = "936619743392459"
	igASBDID      = "129477"
	igClaim       = "0"
	igMobileUA    = "Instagram 275.0.0.27.98 Android (33/13; 420dpi; 1080x2400; samsung; SM-G991B; o1s; exynos2100; en_US; 458229237)"
	shortcodeAlph = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
)

var urlPattern = regexp.MustCompile(`(?i)(?:instagram\.com|instagr\.am)/(?:[\w.]+/)?(?:p|reels?|tv)/([\w-]+)`)

var reCSRFToken = regexp.MustCompile(`(?i)csrftoken=([^;]+)`)

// Extractor extracts media from Instagram posts, reels, and IGTV.
type Extractor struct {
	client *httpx.Client
	pool   *cookie.Pool
}

// NewExtractor creates an Instagram extractor with optional cookie support.
func NewExtractor(client *httpx.Client, pool *cookie.Pool) *Extractor {
	return &Extractor{client: client, pool: pool}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "instagram" }

// CanHandle reports whether the URL is an Instagram post URL.
func (e *Extractor) CanHandle(rawURL string) bool {
	return urlPattern.MatchString(rawURL)
}

// Extract fetches media via GraphQL (GET), falling back to Internal API with cookie.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*extract.Result, error) {
	matches := urlPattern.FindStringSubmatch(rawURL)
	if len(matches) < 2 {
		return nil, extract.BadRequest("invalid instagram URL")
	}
	shortcode := matches[1]

	// Attempt 1: GraphQL public (no cookie).
	if result, err := e.extractGraphQL(ctx, shortcode, ""); err == nil && len(result.Media) > 0 {
		return result, nil
	}

	// Attempt 2: GraphQL with cookie from pool.
	if e.pool != nil {
		if acc, ok := e.pool.Get("instagram.com"); ok {
			if result, err := e.extractGraphQL(ctx, shortcode, acc.RawHeader); err == nil && len(result.Media) > 0 {
				e.pool.RecordSuccess(acc.ID)
				return result, nil
			} else {
				e.pool.RecordFailure(acc.ID)
			}

			// Attempt 3: Internal API with cookie (mobile endpoint).
			mediaID, idErr := shortcodeToMediaID(shortcode)
			if idErr == nil {
				if result, err := e.extractInternalAPI(ctx, mediaID, acc.RawHeader); err == nil && len(result.Media) > 0 {
					e.pool.RecordSuccess(acc.ID)
					return result, nil
				}
			}
		}
	}

	return nil, extract.AuthRequired()
}

// extractGraphQL fetches via the GraphQL endpoint using GET + query params.
func (e *Extractor) extractGraphQL(ctx context.Context, shortcode, rawCookie string) (*extract.Result, error) {
	vars := map[string]interface{}{
		"shortcode":               shortcode,
		"fetch_tagged_user_count": nil,
		"hoisted_comment_id":      nil,
		"hoisted_reply_id":        nil,
	}
	varsJSON, _ := json.Marshal(vars)

	apiURL := fmt.Sprintf("%s?doc_id=%s&variables=%s", graphQLAPI, graphQLDocID, url.QueryEscape(string(varsJSON)))

	req := e.client.Get(apiURL).
		Header("Accept", "*/*").
		Header("Accept-Language", "en-US,en;q=0.9").
		Header("X-IG-App-ID", igAppID).
		Header("X-ASBD-ID", igASBDID).
		Header("X-IG-WWW-Claim", igClaim).
		Header("Sec-Fetch-Dest", "empty").
		Header("Sec-Fetch-Mode", "cors").
		Header("Sec-Fetch-Site", "same-origin").
		Referer("https://www.instagram.com/")

	if rawCookie != "" {
		req = req.Cookie(rawCookie)
	}

	body, err := req.FetchJSON(ctx)
	if err != nil {
		return nil, extract.Upstream("instagram graphql failed", err)
	}

	var payload struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Data    struct {
			Media graphQLMedia `json:"xdt_shortcode_media"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return nil, extract.Upstream("invalid instagram payload", err)
	}
	if strings.EqualFold(payload.Status, "fail") {
		return nil, classifyMessage(payload.Message)
	}
	if payload.Data.Media.ID == "" {
		return nil, extract.NoMedia()
	}

	return parseGraphQLMedia(payload.Data.Media), nil
}

// extractInternalAPI fetches via the mobile Internal API (requires cookie + CSRF).
func (e *Extractor) extractInternalAPI(ctx context.Context, mediaID, rawCookie string) (*extract.Result, error) {
	csrf := extractCSRFToken(rawCookie)
	if csrf == "" {
		return nil, extract.AuthRequired()
	}

	apiURL := fmt.Sprintf("%s/media/%s/info/", internalAPI, mediaID)

	body, err := e.client.Get(apiURL).
		Header("Accept", "*/*").
		Header("Accept-Language", "en-US,en;q=0.9").
		Header("User-Agent", igMobileUA).
		Header("X-IG-App-ID", igAppID).
		Header("X-ASBD-ID", igASBDID).
		Header("X-CSRFToken", csrf).
		Header("X-IG-WWW-Claim", igClaim).
		Header("Sec-Fetch-Dest", "empty").
		Header("Sec-Fetch-Mode", "cors").
		Header("Sec-Fetch-Site", "same-site").
		Cookie(rawCookie).
		FetchJSON(ctx)
	if err != nil {
		return nil, extract.Upstream("instagram internal api failed", err)
	}

	var payload struct {
		Items   []internalMediaItem `json:"items"`
		Status  string              `json:"status"`
		Message string              `json:"message"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return nil, extract.Upstream("invalid instagram api payload", err)
	}
	if !strings.EqualFold(payload.Status, "ok") || len(payload.Items) == 0 {
		return nil, extract.NoMedia()
	}

	return parseInternalMedia(payload.Items[0]), nil
}

// shortcodeToMediaID converts an Instagram shortcode to a numeric media ID.
func shortcodeToMediaID(shortcode string) (string, error) {
	mediaID := big.NewInt(0)
	base := big.NewInt(64)
	for _, r := range shortcode {
		idx := strings.IndexRune(shortcodeAlph, r)
		if idx < 0 {
			return "", fmt.Errorf("invalid shortcode character: %c", r)
		}
		mediaID.Mul(mediaID, base)
		mediaID.Add(mediaID, big.NewInt(int64(idx)))
	}
	return mediaID.String(), nil
}

// extractCSRFToken pulls the csrftoken value from a cookie header string.
func extractCSRFToken(cookie string) string {
	if m := reCSRFToken.FindStringSubmatch(cookie); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// classifyMessage maps Instagram error messages to typed errors.
func classifyMessage(msg string) error {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "login") || strings.Contains(lower, "logged"):
		return extract.AuthRequired()
	case strings.Contains(lower, "not found") || strings.Contains(lower, "does not exist"):
		return extract.NoMedia()
	default:
		return extract.AuthRequired()
	}
}
