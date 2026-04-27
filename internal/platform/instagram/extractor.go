package instagram

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/outbound"
	"fetchmoona/internal/platform/probe"
)

const (
	graphQLAPI         = "https://www.instagram.com/graphql/query"
	graphQLDocID       = "8845758582119845"
	internalAPI        = "https://i.instagram.com/api/v1"
	instagramAppID     = "936619743392459"
	instagramASBDID    = "129477"
	instagramClaim     = "0"
	instagramUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	instagramMobileUA  = "Instagram 275.0.0.27.98 Android (33/13; 420dpi; 1080x2400; samsung; SM-G991B; o1s; exynos2100; en_US; 458229237)"
	shortcodeAlphabet  = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
)

var (
	shortcodeRegex = regexp.MustCompile(`(?i)(?:instagram\.com|instagr\.am)/(?:p|reels?|tv)/([A-Za-z0-9_-]+)`)
	storyRegex     = regexp.MustCompile(`(?i)instagram\.com/stories/([\w.-]+)(?:/(\d+))?`)
)

type Extractor struct{ client probe.Getter }

type displayResource struct {
	Src    string `json:"src"`
	Width  int    `json:"config_width"`
	Height int    `json:"config_height"`
}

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
	TakenAtTimestamp int64 `json:"taken_at_timestamp"`
	VideoViewCount   int64 `json:"video_view_count"`
	Caption          struct {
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

type internalMediaItem struct {
	ID            string `json:"id"`
	Code          string `json:"code"`
	MediaType     int    `json:"media_type"`
	TakenAt       int64  `json:"taken_at"`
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
	} `json:"user"`
	Caption struct {
		Text string `json:"text"`
	} `json:"caption"`
	LikeCount    int64 `json:"like_count"`
	CommentCount int64 `json:"comment_count"`
	PlayCount    int64 `json:"play_count"`
	ViewCount    int64 `json:"view_count"`
}

type storyResponse struct {
	ReelsMedia []storyReel          `json:"reels_media"`
	Reels      map[string]storyReel `json:"reels"`
	Status     string               `json:"status"`
}

type storyReel struct {
	ID   string `json:"id"`
	User struct {
		Username string `json:"username"`
		FullName string `json:"full_name"`
	} `json:"user"`
	Items []internalMediaItem `json:"items"`
}

type parsedResult struct {
	id           string
	shortcode    string
	authorName   string
	authorHandle string
	caption      string
	contentType  string
	views        int64
	likes        int64
	comments     int64
	items        []extract.MediaItem
}

func formatIGQualityLabel(width, height int, isVideo bool) string {
	if width <= 0 || height <= 0 {
		return "original"
	}
	if !isVideo {
		return fmt.Sprintf("%dx%d", width, height)
	}
	label := fmt.Sprintf("%dx%d/%dp", width, height, height)
	if height >= 720 {
		return fmt.Sprintf("%s (HD)", label)
	}
	if height >= 480 {
		return fmt.Sprintf("%s (SD)", label)
	}
	return label
}

func NewExtractor(client probe.Getter) *Extractor {
	if client == nil {
		c := outbound.NewDefaultHTTPClient()
		client = probe.GetterFunc(func(ctx context.Context, rawURL string, headers map[string]string) (*http.Response, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
			if err != nil {
				return nil, err
			}
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			return c.Do(req)
		})
	}
	return &Extractor{client: client}
}

func Match(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	return h == "instagram.com" || h == "www.instagram.com" || h == "instagr.am"
}
func (e *Extractor) Match(rawURL string) bool { return Match(rawURL) }

func (e *Extractor) Extract(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error) {
	if username := extractStoryUsername(rawURL); username != "" {
		return e.extractStory(ctx, rawURL, username, opts)
	}
	shortcode := extractShortcode(rawURL)
	if shortcode == "" {
		return nil, extract.Wrap(extract.KindInvalidInput, extract.ErrMsgInvalidURL, nil)
	}
	result, err := e.extractGraphQL(ctx, rawURL, shortcode, opts)
	if err == nil && result != nil && len(result.items) > 0 {
		return buildResult(rawURL, result), nil
	}
	if strings.TrimSpace(opts.CookieHeader) != "" {
		mediaID, idErr := shortcodeToMediaID(shortcode)
		if idErr == nil {
			if apiResult, apiErr := e.extractInternalAPI(ctx, rawURL, mediaID, opts.CookieHeader); apiErr == nil && apiResult != nil && len(apiResult.items) > 0 {
				return buildResult(rawURL, apiResult), nil
			}
		}
	}
	if err != nil {
		return nil, err
	}
	return nil, extract.WrapCode(extract.KindExtractionFailed, extract.ErrCodeNoMedia, extract.ErrMsgNoMediaFound, false, nil)
}

func (e *Extractor) extractGraphQL(ctx context.Context, rawURL, shortcode string, opts extract.ExtractOptions) (*parsedResult, error) {
	variables := fmt.Sprintf(`{"shortcode":"%s","fetch_tagged_user_count":null,"hoisted_comment_id":null,"hoisted_reply_id":null}`, shortcode)
	apiURL := fmt.Sprintf("%s?doc_id=%s&variables=%s", graphQLAPI, graphQLDocID, url.QueryEscape(variables))
	headers := instagramWebHeaders()
	if opts.UseAuth && opts.CookieHeader != "" {
		headers["Cookie"] = opts.CookieHeader
	}
	resp, err := e.client.Get(ctx, apiURL, headers)
	if err != nil {
		return nil, extract.Wrap(extract.KindUpstreamFailure, extract.ErrMsgUpstreamFailure, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, extract.Wrap(extract.KindUpstreamFailure, extract.ErrMsgUpstreamFailure, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, instagramStatusError(resp.StatusCode)
	}
	var payload struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Data    struct {
			Media graphQLMedia `json:"xdt_shortcode_media"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, extract.Wrap(extract.KindExtractionFailed, "invalid instagram payload", err)
	}
	if strings.EqualFold(payload.Status, "fail") {
		return nil, instagramMessageError(payload.Message)
	}
	m := payload.Data.Media
	if m.ID == "" {
		return nil, extract.WrapCode(extract.KindExtractionFailed, extract.ErrCodeNoMedia, "instagram media not found or private", false, nil)
	}
	return parseGraphQLMedia(rawURL, m), nil
}

func (e *Extractor) extractInternalAPI(ctx context.Context, rawURL, mediaID, cookie string) (*parsedResult, error) {
	csrf := extractCSRFToken(cookie)
	if csrf == "" {
		return nil, extract.WrapCode(extract.KindAuthRequired, "instagram_auth_required", "instagram requires a valid cookie", false, nil)
	}
	apiURL := fmt.Sprintf("%s/media/%s/info/", internalAPI, mediaID)
	resp, err := e.client.Get(ctx, apiURL, instagramMobileHeaders(cookie, csrf))
	if err != nil {
		return nil, extract.Wrap(extract.KindUpstreamFailure, extract.ErrMsgUpstreamFailure, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, extract.Wrap(extract.KindUpstreamFailure, extract.ErrMsgUpstreamFailure, err)
	}
	var payload struct {
		Items   []internalMediaItem `json:"items"`
		Status  string              `json:"status"`
		Message string              `json:"message"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, extract.Wrap(extract.KindExtractionFailed, "invalid instagram api payload", err)
	}
	if resp.StatusCode != http.StatusOK || !strings.EqualFold(payload.Status, "ok") {
		if resp.StatusCode != http.StatusOK {
			return nil, instagramStatusError(resp.StatusCode)
		}
		return nil, instagramMessageError(payload.Message)
	}
	if len(payload.Items) == 0 {
		return nil, extract.WrapCode(extract.KindExtractionFailed, extract.ErrCodeNoMedia, extract.ErrMsgNoMediaFound, false, nil)
	}
	return parseInternalMedia(rawURL, payload.Items[0]), nil
}

func (e *Extractor) extractStory(ctx context.Context, rawURL, username string, opts extract.ExtractOptions) (*extract.Result, error) {
	cookie := strings.TrimSpace(opts.CookieHeader)
	if cookie == "" {
		return nil, extract.WrapCode(extract.KindAuthRequired, "instagram_story_auth_required", "instagram stories require authentication", false, nil)
	}
	csrf := extractCSRFToken(cookie)
	if csrf == "" {
		return nil, extract.WrapCode(extract.KindAuthRequired, "instagram_auth_required", "instagram requires a valid cookie", false, nil)
	}
	userURL := fmt.Sprintf("%s/users/web_profile_info/?username=%s", internalAPI, url.QueryEscape(username))
	resp, err := e.client.Get(ctx, userURL, instagramMobileHeaders(cookie, csrf))
	if err != nil {
		return nil, extract.Wrap(extract.KindUpstreamFailure, extract.ErrMsgUpstreamFailure, err)
	}
	defer resp.Body.Close()
	var userPayload struct {
		Data struct {
			User struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&userPayload); err != nil {
		return nil, extract.Wrap(extract.KindExtractionFailed, "invalid instagram user payload", err)
	}
	if resp.StatusCode != http.StatusOK || userPayload.Data.User.ID == "" {
		return nil, instagramStatusError(resp.StatusCode)
	}
	storiesURL := fmt.Sprintf("%s/feed/reels_media/?reel_ids=%s", internalAPI, url.QueryEscape(userPayload.Data.User.ID))
	storyResp, err := e.client.Get(ctx, storiesURL, instagramMobileHeaders(cookie, csrf))
	if err != nil {
		return nil, extract.Wrap(extract.KindUpstreamFailure, extract.ErrMsgUpstreamFailure, err)
	}
	defer storyResp.Body.Close()
	var payload storyResponse
	if err := json.NewDecoder(storyResp.Body).Decode(&payload); err != nil {
		return nil, extract.Wrap(extract.KindExtractionFailed, "invalid instagram story payload", err)
	}
	if storyResp.StatusCode != http.StatusOK || !strings.EqualFold(payload.Status, "ok") {
		return nil, instagramStatusError(storyResp.StatusCode)
	}
	reel, ok := firstStoryReel(payload)
	if !ok || len(reel.Items) == 0 {
		return nil, extract.WrapCode(extract.KindExtractionFailed, "instagram_story_expired", "story not found or expired", false, nil)
	}
	return buildResult(rawURL, parseStoryMedia(rawURL, reel)), nil
}

func parseGraphQLMedia(rawURL string, m graphQLMedia) *parsedResult {
	caption := ""
	if len(m.Caption.Edges) > 0 {
		caption = strings.TrimSpace(m.Caption.Edges[0].Node.Text)
	}
	items := []extract.MediaItem{}
	appendNode := func(index int, isVideo bool, displayURL string, resources []displayResource, videoURL string, width, height int) {
		if isVideo {
			appendMediaItem(&items, index, "video", displayURL, videoURL, width, height, rawURL)
			return
		}
		bestURL, bestWidth, bestHeight := bestDisplayURL(displayURL, resources, width, height)
		appendMediaItem(&items, index, "image", bestURL, bestURL, bestWidth, bestHeight, rawURL)
	}
	if strings.Contains(strings.ToLower(m.Typename), "sidecar") {
		for i, edge := range m.Sidecar.Edges {
			n := edge.Node
			appendNode(i, n.IsVideo, n.DisplayURL, n.DisplayResources, n.VideoURL, n.Dimensions.Width, n.Dimensions.Height)
		}
	} else {
		appendNode(0, m.IsVideo, m.DisplayURL, m.DisplayResources, m.VideoURL, m.Dimensions.Width, m.Dimensions.Height)
	}
	return &parsedResult{id: m.ID, shortcode: firstNonEmpty(m.Shortcode, extractShortcode(rawURL)), authorName: strings.TrimSpace(m.Owner.FullName), authorHandle: strings.TrimSpace(m.Owner.Username), caption: caption, contentType: detectContentType(rawURL, items), views: m.VideoViewCount, likes: m.PreviewLike.Count, comments: m.CommentCount.Count, items: items}
}

func parseInternalMedia(rawURL string, item internalMediaItem) *parsedResult {
	items := []extract.MediaItem{}
	appendInternal := func(index int, media internalMediaItem) {
		switch media.MediaType {
		case 2:
			v := bestVideoVersion(media.VideoVersions)
			thumb, _, _ := bestImageCandidate(media.ImageVersions.Candidates)
			appendMediaItem(&items, index, "video", thumb, v.url, v.width, v.height, rawURL)
		case 1:
			img, width, height := bestImageCandidate(media.ImageVersions.Candidates)
			appendMediaItem(&items, index, "image", img, img, width, height, rawURL)
		}
	}
	if item.MediaType == 8 {
		for i, media := range item.CarouselMedia {
			appendInternal(i, media)
		}
	} else {
		appendInternal(0, item)
	}
	views := item.PlayCount
	if views == 0 {
		views = item.ViewCount
	}
	return &parsedResult{id: item.ID, shortcode: item.Code, authorName: strings.TrimSpace(item.User.FullName), authorHandle: strings.TrimSpace(item.User.Username), caption: strings.TrimSpace(item.Caption.Text), contentType: detectContentType(rawURL, items), views: views, likes: item.LikeCount, comments: item.CommentCount, items: items}
}

func parseStoryMedia(rawURL string, reel storyReel) *parsedResult {
	items := []extract.MediaItem{}
	for i, item := range reel.Items {
		switch item.MediaType {
		case 2:
			v := bestVideoVersion(item.VideoVersions)
			thumb, _, _ := bestImageCandidate(item.ImageVersions.Candidates)
			appendMediaItem(&items, i, "video", thumb, v.url, v.width, v.height, rawURL)
		case 1:
			img, width, height := bestImageCandidate(item.ImageVersions.Candidates)
			appendMediaItem(&items, i, "image", img, img, width, height, rawURL)
		}
	}
	return &parsedResult{id: reel.ID, authorName: strings.TrimSpace(reel.User.FullName), authorHandle: strings.TrimSpace(reel.User.Username), caption: "Instagram story", contentType: "story", items: items}
}

func appendMediaItem(items *[]extract.MediaItem, index int, itemType, thumbnail, sourceURL string, width, height int, referer string) {
	sourceURL = strings.TrimSpace(sourceURL)
	if sourceURL == "" {
		return
	}
	container := "jpg"
	mimeType := "image/jpeg"
	hasAudio, hasVideo, progressive := false, false, false
	if itemType == "video" {
		container = "mp4"
		mimeType = "video/mp4"
		hasAudio, hasVideo, progressive = true, true, true
	}
	*items = append(*items, extract.MediaItem{Index: index, Type: itemType, ThumbnailURL: strings.TrimSpace(thumbnail), Sources: []extract.MediaSource{{Quality: formatIGQualityLabel(width, height, itemType == "video"), URL: sourceURL, Referer: referer, Origin: extract.SourceOrigin(referer), MIMEType: mimeType, Protocol: "https", Container: container, Width: width, Height: height, HasAudio: hasAudio, HasVideo: hasVideo, IsProgressive: progressive}}})
}

func buildResult(rawURL string, parsed *parsedResult) *extract.Result {
	return extract.NewResultBuilder(rawURL, "instagram", "native").ContentType(parsed.contentType).Title(cleanInstagramTitle(parsed.caption, parsed.authorHandle)).Author(parsed.authorName, parsed.authorHandle).Engagement(parsed.views, parsed.likes, parsed.comments, 0, 0).Media(parsed.items).Build()
}

func bestDisplayURL(displayURL string, resources []displayResource, fallbackWidth, fallbackHeight int) (string, int, int) {
	bestURL := strings.TrimSpace(displayURL)
	bestWidth, bestHeight := fallbackWidth, fallbackHeight
	for _, resource := range resources {
		if strings.TrimSpace(resource.Src) != "" && resource.Width > bestWidth {
			bestURL = strings.TrimSpace(resource.Src)
			bestWidth = resource.Width
			bestHeight = resource.Height
		}
	}
	return bestURL, bestWidth, bestHeight
}

type videoVersion struct {
	url           string
	width, height int
}

func bestVideoVersion(values []struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	URL    string `json:"url"`
}) videoVersion {
	var best videoVersion
	for _, value := range values {
		if strings.TrimSpace(value.URL) != "" && value.Width >= best.width {
			best = videoVersion{url: strings.TrimSpace(value.URL), width: value.Width, height: value.Height}
		}
	}
	return best
}

func bestImageCandidate(values []struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	URL    string `json:"url"`
}) (string, int, int) {
	bestURL := ""
	bestWidth, bestHeight := 0, 0
	for _, value := range values {
		if strings.TrimSpace(value.URL) != "" && value.Width >= bestWidth {
			bestURL = strings.TrimSpace(value.URL)
			bestWidth = value.Width
			bestHeight = value.Height
		}
	}
	return bestURL, bestWidth, bestHeight
}

func extractShortcode(rawURL string) string {
	if match := shortcodeRegex.FindStringSubmatch(rawURL); len(match) == 2 {
		return match[1]
	}
	return ""
}

func extractStoryUsername(rawURL string) string {
	if match := storyRegex.FindStringSubmatch(rawURL); len(match) > 1 {
		return match[1]
	}
	return ""
}

func shortcodeToMediaID(shortcode string) (string, error) {
	mediaID := big.NewInt(0)
	base := big.NewInt(64)
	for _, r := range shortcode {
		idx := strings.IndexRune(shortcodeAlphabet, r)
		if idx < 0 {
			return "", fmt.Errorf("invalid shortcode")
		}
		mediaID.Mul(mediaID, base)
		mediaID.Add(mediaID, big.NewInt(int64(idx)))
	}
	return mediaID.String(), nil
}

func extractCSRFToken(cookie string) string {
	match := regexp.MustCompile(`(?i)csrftoken=([^;]+)`).FindStringSubmatch(cookie)
	if len(match) > 1 {
		return strings.TrimSpace(match[1])
	}
	return ""
}

func instagramWebHeaders() map[string]string {
	return map[string]string{"Accept": "*/*", "Accept-Language": "en-US,en;q=0.9", "User-Agent": instagramUserAgent, "X-IG-App-ID": instagramAppID, "X-ASBD-ID": instagramASBDID, "X-IG-WWW-Claim": instagramClaim, "Sec-Fetch-Dest": "empty", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Site": "same-origin"}
}

func instagramMobileHeaders(cookie, csrf string) map[string]string {
	return map[string]string{"Accept": "*/*", "Accept-Language": "en-US,en;q=0.9", "User-Agent": instagramMobileUA, "X-IG-App-ID": instagramAppID, "X-ASBD-ID": instagramASBDID, "X-CSRFToken": csrf, "X-IG-WWW-Claim": instagramClaim, "Cookie": cookie, "Sec-Fetch-Dest": "empty", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Site": "same-site"}
}

func instagramStatusError(status int) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return extract.WrapCode(extract.KindAuthRequired, "instagram_auth_required", "instagram requires authentication for this content", false, nil)
	case http.StatusNotFound:
		return extract.WrapCode(extract.KindExtractionFailed, "instagram_media_not_found", "instagram media is unavailable or no longer exists", false, nil)
	case http.StatusTooManyRequests:
		return extract.WrapCode(extract.KindRateLimited, "instagram_rate_limited", "instagram temporarily rate limited the request", true, nil)
	default:
		return extract.WrapCode(extract.KindUpstreamFailure, "instagram_upstream_status", fmt.Sprintf("instagram upstream returned status %d", status), status >= http.StatusInternalServerError, nil)
	}
}

func instagramMessageError(message string) error {
	lower := strings.ToLower(strings.TrimSpace(message))
	switch {
	case strings.Contains(lower, "login") || strings.Contains(lower, "logged"):
		return extract.WrapCode(extract.KindAuthRequired, "instagram_auth_required", "instagram requires authentication for this content", false, nil)
	case strings.Contains(lower, "not found") || strings.Contains(lower, "does not exist"):
		return extract.WrapCode(extract.KindExtractionFailed, "instagram_media_not_found", "instagram media is unavailable or no longer exists", false, nil)
	case strings.Contains(lower, "private"):
		return extract.WrapCode(extract.KindAuthRequired, "instagram_private", "instagram content is private", false, nil)
	default:
		return extract.WrapCode(extract.KindExtractionFailed, "instagram_extraction_failed", firstNonEmpty(message, "instagram extraction failed"), false, nil)
	}
}

func firstStoryReel(payload storyResponse) (storyReel, bool) {
	if len(payload.ReelsMedia) > 0 {
		return payload.ReelsMedia[0], true
	}
	for _, reel := range payload.Reels {
		return reel, true
	}
	return storyReel{}, false
}

func detectContentType(rawURL string, items []extract.MediaItem) string {
	lower := strings.ToLower(rawURL)
	if strings.Contains(lower, "/stories/") {
		return "story"
	}
	if strings.Contains(lower, "/reel/") || strings.Contains(lower, "/reels/") || (len(items) == 1 && items[0].Type == "video") {
		return "video"
	}
	if len(items) == 1 && items[0].Type == "image" {
		return "image"
	}
	return "post"
}

func cleanInstagramTitle(caption, handle string) string {
	title := strings.TrimSpace(caption)
	if title != "" {
		fields := strings.Fields(title)
		kept := fields[:0]
		for _, field := range fields {
			if !strings.HasPrefix(field, "#") && !strings.HasPrefix(field, "@") {
				kept = append(kept, field)
			}
		}
		title = strings.Join(kept, " ")
	}
	if len(title) > 100 {
		title = strings.TrimSpace(title[:97]) + "..."
	}
	if title == "" {
		if strings.TrimSpace(handle) != "" {
			return "Instagram post by @" + strings.TrimPrefix(strings.TrimSpace(handle), "@")
		}
		return "Instagram post"
	}
	return title
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
