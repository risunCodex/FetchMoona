package instagram

import (
	"context"
	"encoding/json"
	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader"
	"fmt"
	"math/big"
	"net/url"
	"regexp"
	"strings"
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
	client *browser.Client
	pool   *browser.Pool
}

// NewExtractor creates an Instagram extractor with optional cookie support.
func NewExtractor(client *browser.Client, pool *browser.Pool) *Extractor {
	return &Extractor{client: client, pool: pool}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "instagram" }

// CanHandle reports whether the URL is an Instagram post URL.
func (e *Extractor) CanHandle(rawURL string) bool {
	return urlPattern.MatchString(rawURL)
}

// Extract fetches media via GraphQL (GET), falling back to Internal API with browser.
// Failures here must stay non-terminal so registry can try yt-dlp.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*downloader.Result, error) {
	matches := urlPattern.FindStringSubmatch(rawURL)
	if len(matches) < 2 {
		return nil, downloader.BadRequest("invalid instagram URL")
	}
	shortcode := matches[1]

	var lastErr error

	// Attempt 1: GraphQL public (no cookie).
	if result, err := e.extractGraphQL(ctx, shortcode, ""); err == nil && len(result.Media) > 0 {
		return result, nil
	} else if err != nil {
		lastErr = err
	}

	// Attempt 2: GraphQL with cookie from pool.
	if e.pool != nil {
		if acc, ok := e.pool.Get("instagram.com"); ok {
			if result, err := e.extractGraphQL(ctx, shortcode, acc.RawHeader); err == nil && len(result.Media) > 0 {
				e.pool.RecordSuccess(acc.ID)
				return result, nil
			} else {
				e.pool.RecordFailure(acc.ID)
				if err != nil {
					lastErr = err
				}
			}

			// Attempt 3: Internal API with cookie (mobile endpoint).
			mediaID, idErr := shortcodeToMediaID(shortcode)
			if idErr == nil {
				if result, err := e.extractInternalAPI(ctx, mediaID, acc.RawHeader); err == nil && len(result.Media) > 0 {
					e.pool.RecordSuccess(acc.ID)
					return result, nil
				} else if err != nil {
					lastErr = err
				}
			}
		}
	}

	if lastErr != nil {
		return nil, lastErr
	}
	// GraphQL often returns status=ok with null data without cookies.
	// Prefer upstream over auth so callers try yt-dlp instead of hard-stopping on login copy.
	return nil, downloader.Upstream("instagram extraction failed", nil)
}

// extractGraphQL fetches via the GraphQL endpoint using GET + query params.
func (e *Extractor) extractGraphQL(ctx context.Context, shortcode, rawCookie string) (*downloader.Result, error) {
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
		return nil, downloader.Upstream("instagram graphql failed", err)
	}

	var payload struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Data *struct {
			Media graphQLMedia `json:"xdt_shortcode_media"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return nil, downloader.Upstream("invalid instagram payload", err)
	}
	if strings.EqualFold(payload.Status, "fail") {
		return nil, classifyMessage(payload.Message)
	}
	if len(payload.Errors) > 0 {
		msg := strings.TrimSpace(payload.Errors[0].Message)
		if msg == "" {
			msg = "instagram graphql execution error"
		}
		return nil, downloader.Upstream(msg, nil)
	}
	if payload.Data == nil || payload.Data.Media.ID == "" {
		return nil, downloader.NoMedia()
	}

	return parseGraphQLMedia(payload.Data.Media), nil
}

// extractInternalAPI fetches via the mobile Internal API (requires cookie + CSRF).
func (e *Extractor) extractInternalAPI(ctx context.Context, mediaID, rawCookie string) (*downloader.Result, error) {
	csrf := extractCSRFToken(rawCookie)
	if csrf == "" {
		return nil, downloader.AuthRequired()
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
		return nil, downloader.Upstream("instagram internal api failed", err)
	}

	var payload struct {
		Items   []internalMediaItem `json:"items"`
		Status  string              `json:"status"`
		Message string              `json:"message"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return nil, downloader.Upstream("invalid instagram api payload", err)
	}
	if !strings.EqualFold(payload.Status, "ok") || len(payload.Items) == 0 {
		return nil, downloader.NoMedia()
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
		return downloader.AuthRequired()
	case strings.Contains(lower, "not found") || strings.Contains(lower, "does not exist"):
		return downloader.NoMedia()
	default:
		return downloader.AuthRequired()
	}
}

// graphQLMedia mirrors Instagram's GraphQL media response structure.
type graphQLMedia struct {
	ID               string            `json:"id"`
	Shortcode        string            `json:"shortcode"`
	Typename         string            `json:"__typename"`
	DisplayURL       string            `json:"display_url"`
	DisplayResources []displayResource `json:"display_resources"`
	VideoURL         string            `json:"video_url"`
	IsVideo          bool              `json:"is_video"`
	Dimensions       struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"dimensions"`
	VideoViewCount int64 `json:"video_view_count"`
	Caption        struct {
		Edges []struct {
			Node struct {
				Text string `json:"text"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"edge_media_to_caption"`
	PreviewLike struct {
		Count int64 `json:"count"`
	} `json:"edge_media_preview_like"`
	CommentCount struct {
		Count int64 `json:"count"`
	} `json:"edge_media_to_comment"`
	Owner struct {
		Username string `json:"username"`
		FullName string `json:"full_name"`
		ID       string `json:"id"`
	} `json:"owner"`
	Sidecar struct {
		Edges []struct {
			Node graphQLSidecarNode `json:"node"`
		} `json:"edges"`
	} `json:"edge_sidecar_to_children"`
}

type graphQLSidecarNode struct {
	Typename         string            `json:"__typename"`
	DisplayURL       string            `json:"display_url"`
	DisplayResources []displayResource `json:"display_resources"`
	VideoURL         string            `json:"video_url"`
	IsVideo          bool              `json:"is_video"`
	Dimensions       struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"dimensions"`
}

type displayResource struct {
	Src    string `json:"src"`
	Width  int    `json:"config_width"`
	Height int    `json:"config_height"`
}

// internalMediaItem mirrors Instagram's Internal API media response.
type internalMediaItem struct {
	ID            string `json:"id"`
	Code          string `json:"code"`
	MediaType     int    `json:"media_type"`
	VideoVersions []struct {
		Width  int    `json:"width"`
		Height int    `json:"height"`
		URL    string `json:"url"`
	} `json:"video_versions"`
	ImageVersions struct {
		Candidates []struct {
			Width  int    `json:"width"`
			Height int    `json:"height"`
			URL    string `json:"url"`
		} `json:"candidates"`
	} `json:"image_versions2"`
	CarouselMedia []internalMediaItem `json:"carousel_media"`
	User          struct {
		Username string `json:"username"`
		FullName string `json:"full_name"`
		ID       string `json:"id"`
	} `json:"user"`
	Caption struct {
		Text string `json:"text"`
	} `json:"caption"`
	LikeCount    int64 `json:"like_count"`
	CommentCount int64 `json:"comment_count"`
	PlayCount    int64 `json:"play_count"`
	ViewCount    int64 `json:"view_count"`
}

// parseGraphQLMedia converts a GraphQL media struct into an downloader.Result.
func parseGraphQLMedia(m graphQLMedia) *downloader.Result {
	result := &downloader.Result{
		Platform: "instagram",
		PostID:   m.Shortcode,
		Author:   m.Owner.Username,
		AuthorID: m.Owner.ID,
		Media:    []downloader.MediaItem{},
	}

	// Caption
	if len(m.Caption.Edges) > 0 {
		result.Title = cleanCaption(m.Caption.Edges[0].Node.Text)
	}
	if result.Title == "" && m.Owner.Username != "" {
		result.Title = fmt.Sprintf("Instagram post by @%s", m.Owner.Username)
	}

	// Sidecar (carousel)
	if strings.Contains(strings.ToLower(m.Typename), "sidecar") && len(m.Sidecar.Edges) > 0 {
		for _, edge := range m.Sidecar.Edges {
			n := edge.Node
			if n.IsVideo && n.VideoURL != "" {
				result.Media = append(result.Media, downloader.MediaItem{
					Quality: downloader.QualityLabel(n.Dimensions.Width, n.Dimensions.Height, true),
					URL:     n.VideoURL,
					Ext:     "mp4",
					Width:   n.Dimensions.Width,
					Height:  n.Dimensions.Height,
				})
			} else {
				bestURL, w, h := bestDisplay(n.DisplayURL, n.DisplayResources, n.Dimensions.Width, n.Dimensions.Height)
				result.Media = append(result.Media, downloader.MediaItem{
					Quality: downloader.QualityLabel(w, h, false),
					URL:     bestURL,
					Ext:     "jpg",
					Width:   w,
					Height:  h,
				})
			}
		}
	} else {
		// Single media
		if m.IsVideo && m.VideoURL != "" {
			result.Media = append(result.Media, downloader.MediaItem{
				Quality: downloader.QualityLabel(m.Dimensions.Width, m.Dimensions.Height, true),
				URL:     m.VideoURL,
				Ext:     "mp4",
				Width:   m.Dimensions.Width,
				Height:  m.Dimensions.Height,
			})
		} else if m.DisplayURL != "" {
			bestURL, w, h := bestDisplay(m.DisplayURL, m.DisplayResources, m.Dimensions.Width, m.Dimensions.Height)
			if bestURL != "" {
				result.Media = append(result.Media, downloader.MediaItem{
					Quality: downloader.QualityLabel(w, h, false),
					URL:     bestURL,
					Ext:     "jpg",
					Width:   w,
					Height:  h,
				})
			}
		}
	}

	// Thumbnail
	if m.DisplayURL != "" {
		result.Thumbnail = m.DisplayURL
	}

	// Content type
	result.ContentType = detectContentType(result.Media)

	// Engagement
	if m.VideoViewCount > 0 {
		result.Engagement.Views = downloader.Int64Ptr(m.VideoViewCount)
	}
	if m.PreviewLike.Count > 0 {
		result.Engagement.Likes = downloader.Int64Ptr(m.PreviewLike.Count)
	}
	if m.CommentCount.Count > 0 {
		result.Engagement.Comments = downloader.Int64Ptr(m.CommentCount.Count)
	}

	return result
}

// parseInternalMedia converts an Internal API media item into an downloader.Result.
func parseInternalMedia(item internalMediaItem) *downloader.Result {
	result := &downloader.Result{
		Platform: "instagram",
		PostID:   item.Code,
		Author:   item.User.Username,
		AuthorID: item.User.ID,
		Title:    cleanCaption(item.Caption.Text),
		Media:    []downloader.MediaItem{},
	}

	appendItem := func(mi internalMediaItem) {
		switch mi.MediaType {
		case 2: // Video
			best := bestVideoVersion(mi.VideoVersions)
			if best.URL != "" {
				result.Media = append(result.Media, downloader.MediaItem{
					Quality: downloader.QualityLabel(best.Width, best.Height, true),
					URL:     best.URL,
					Ext:     "mp4",
					Width:   best.Width,
					Height:  best.Height,
				})
			}
		case 1: // Image
			best := bestImageCandidate(mi.ImageVersions.Candidates)
			if best.URL != "" {
				result.Media = append(result.Media, downloader.MediaItem{
					Quality: downloader.QualityLabel(best.Width, best.Height, false),
					URL:     best.URL,
					Ext:     "jpg",
					Width:   best.Width,
					Height:  best.Height,
				})
			}
		}
	}

	if item.MediaType == 8 { // Carousel
		for _, cm := range item.CarouselMedia {
			appendItem(cm)
		}
	} else {
		appendItem(item)
	}

	// Thumbnail from first image candidate
	if len(item.ImageVersions.Candidates) > 0 {
		result.Thumbnail = item.ImageVersions.Candidates[0].URL
	}

	result.ContentType = detectContentType(result.Media)

	views := item.PlayCount
	if views == 0 {
		views = item.ViewCount
	}
	if views > 0 {
		result.Engagement.Views = downloader.Int64Ptr(views)
	}
	if item.LikeCount > 0 {
		result.Engagement.Likes = downloader.Int64Ptr(item.LikeCount)
	}
	if item.CommentCount > 0 {
		result.Engagement.Comments = downloader.Int64Ptr(item.CommentCount)
	}

	return result
}

type videoVer struct {
	URL           string
	Width, Height int
}

func bestVideoVersion(versions []struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	URL    string `json:"url"`
}) videoVer {
	var best videoVer
	for _, v := range versions {
		if v.URL != "" && v.Width >= best.Width {
			best = videoVer{URL: v.URL, Width: v.Width, Height: v.Height}
		}
	}
	return best
}

func bestImageCandidate(candidates []struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	URL    string `json:"url"`
}) videoVer {
	var best videoVer
	for _, c := range candidates {
		if c.URL != "" && c.Width >= best.Width {
			best = videoVer{URL: c.URL, Width: c.Width, Height: c.Height}
		}
	}
	return best
}

func bestDisplay(displayURL string, resources []displayResource, fallbackW, fallbackH int) (string, int, int) {
	best := strings.TrimSpace(displayURL)
	w, h := fallbackW, fallbackH
	for _, r := range resources {
		if r.Src != "" && r.Width > w {
			best = r.Src
			w = r.Width
			h = r.Height
		}
	}
	return best, w, h
}

func detectContentType(items []downloader.MediaItem) string {
	if len(items) == 0 {
		return "post"
	}
	if len(items) == 1 {
		if items[0].Ext == "mp4" {
			return "video"
		}
		return "image"
	}
	return "carousel"
}

func cleanCaption(caption string) string {
	title := strings.TrimSpace(caption)
	if title == "" {
		return ""
	}
	// Remove hashtags and mentions for a cleaner title
	fields := strings.Fields(title)
	kept := fields[:0]
	for _, f := range fields {
		if !strings.HasPrefix(f, "#") && !strings.HasPrefix(f, "@") {
			kept = append(kept, f)
		}
	}
	title = strings.Join(kept, " ")
	if len(title) > 100 {
		title = strings.TrimSpace(title[:97]) + "..."
	}
	return title
}
