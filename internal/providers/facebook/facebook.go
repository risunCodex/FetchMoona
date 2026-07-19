package facebook

import (
	"context"
	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader"
	"strconv"
	"strings"
)

// Extractor extracts media from Facebook videos, reels, photos, and stories.
type Extractor struct {
	client *browser.Client
	pool   *browser.Pool
}

// NewExtractor creates a Facebook extractor with optional cookie support.
func NewExtractor(client *browser.Client, pool *browser.Pool) *Extractor {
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
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*downloader.Result, error) {
	// Attempt 1: public fetch (no cookie).
	body, finalURL, err := e.fetch(ctx, rawURL, "")
	if err != nil {
		return nil, downloader.Upstream("facebook fetch failed", err)
	}

	issue := detectAccessIssue(body)
	if issue == accessOK {
		if result, perr := parse(body, rawURL); perr == nil {
			result.SourceURL = canonicalSourceURL(finalURL, rawURL)
			return result, nil
		}
	}

	if issue == accessUnavailable {
		return nil, downloader.NoMedia()
	}

	// Attempt 2: retry with a cookie from the pool.
	if issue.isRetryableWithCookie() && e.pool != nil {
		if acc, ok := e.pool.Get("facebook.com"); ok {
			cbody, cookieFinalURL, cerr := e.fetch(ctx, rawURL, acc.RawHeader)
			if cerr == nil {
				if result, perr := parse(cbody, rawURL); perr == nil {
					result.SourceURL = canonicalSourceURL(cookieFinalURL, rawURL)
					e.pool.RecordSuccess(acc.ID)
					return result, nil
				}
			}
			e.pool.RecordFailure(acc.ID)
		}
		return nil, downloader.AuthRequired()
	}

	// Last resort: parse whatever we have (public media may still be present).
	if result, perr := parse(body, rawURL); perr == nil {
		result.SourceURL = canonicalSourceURL(finalURL, rawURL)
		return result, nil
	}
	if issue.isRetryableWithCookie() {
		return nil, downloader.AuthRequired()
	}
	return nil, downloader.NoMedia()
}

// fetch performs a single page fetch with browser-like headers, returning the
// body and the final URL after redirects.
func canonicalSourceURL(finalURL, originalURL string) string {
	candidate := strings.TrimSpace(originalURL)
	if strings.HasPrefix(finalURL, "https://") {
		candidate = finalURL
	}
	// Drop tracking/share nesting so Origin buttons do not show nested URLs.
	return downloader.CleanOriginURL(candidate)
}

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

// accessIssue classifies why a Facebook page can't be parsed without auth.
type accessIssue int

const (
	accessOK accessIssue = iota
	accessLoginRequired
	accessAgeGate
	accessSensitive
	accessUnavailable
)

// detectAccessIssue inspects page HTML for known access barriers.
func detectAccessIssue(body string) accessIssue {
	lower := strings.ToLower(body)

	// Content unavailable / removed.
	if strings.Contains(lower, "this content isn't available") ||
		strings.Contains(lower, "content isn't available right now") ||
		strings.Contains(lower, "this page isn't available") {
		return accessUnavailable
	}

	// Age restriction.
	if strings.Contains(lower, "age-restricted") ||
		strings.Contains(lower, "confirm your age") ||
		strings.Contains(lower, "you must be 18") {
		return accessAgeGate
	}

	// Sensitive content interstitial.
	if strings.Contains(lower, "sensitive content") ||
		strings.Contains(lower, "this photo may contain") ||
		strings.Contains(lower, "this video may show") {
		return accessSensitive
	}

	// Login wall: only treat as a barrier when there's no parseable media context.
	hasLoginWall := strings.Contains(lower, "you must log in to continue") ||
		strings.Contains(lower, "log in to facebook to start sharing") ||
		strings.Contains(lower, `"loginredirectreason"`)
	hasMedia := strings.Contains(body, "playable_url") ||
		strings.Contains(body, "browser_native_") ||
		strings.Contains(body, "image_uri") ||
		strings.Contains(body, "og:video")
	if hasLoginWall && !hasMedia {
		return accessLoginRequired
	}

	return accessOK
}

// isRetryableWithCookie reports whether a cookie retry is likely to help.
func (a accessIssue) isRetryableWithCookie() bool {
	switch a {
	case accessLoginRequired, accessAgeGate, accessSensitive:
		return true
	default:
		return false
	}
}

// parse builds an downloader.Result from page HTML, using the original URL for
// content-type detection (redirects strip the /reel/ and /share/ markers).
func parse(body, originalURL string) (*downloader.Result, error) {
	result := &downloader.Result{
		Platform:    "facebook",
		ContentType: contentType(originalURL),
		Media:       []downloader.MediaItem{},
	}

	parseMetadata(body, result)

	switch result.ContentType {
	case "image":
		parseImages(body, result)
		if len(result.Media) == 0 {
			parseVideos(body, result)
		}
	default:
		parseVideos(body, result)
		if len(result.Media) == 0 {
			parseImages(body, result)
		}
	}

	parseStats(body, result)

	if len(result.Media) == 0 {
		return nil, downloader.NoMedia()
	}
	return result, nil
}

// parseVideos extracts video formats (HD preferred), de-duplicated by quality.
func parseVideos(body string, result *downloader.Result) {
	add := func(quality, raw string) {
		if raw == "" {
			return
		}
		u := downloader.UnescapeJSON(raw)
		result.Media = append(result.Media, downloader.MediaItem{
			Quality: quality,
			URL:     u,
			Ext:     downloader.ExtOrDefault(u, "mp4"),
		})
	}

	if m := rePlayableHD.FindStringSubmatch(body); len(m) >= 2 {
		add("hd", m[1])
	} else if m := reBrowserHD.FindStringSubmatch(body); len(m) >= 2 {
		add("hd", m[1])
	}
	if m := rePlayable.FindStringSubmatch(body); len(m) >= 2 {
		add("sd", m[1])
	} else if m := reBrowserSD.FindStringSubmatch(body); len(m) >= 2 {
		add("sd", m[1])
	}
	if len(result.Media) == 0 {
		if m := reOgVideo.FindStringSubmatch(body); len(m) >= 2 {
			add("sd", downloader.HTMLUnescape(m[1]))
		}
	}

	if len(result.Media) > 0 {
		w := firstInt(reWidth, body)
		h := firstInt(reHeight, body)
		for i := range result.Media {
			result.Media[i].Width = w
			result.Media[i].Height = h
		}
	}
}

// parseImages extracts image formats, de-duplicated by URL.
func parseImages(body string, result *downloader.Result) {
	seen := make(map[string]bool)
	addAll := func(matches [][]string) {
		for _, m := range matches {
			if len(m) < 2 {
				continue
			}
			u := downloader.UnescapeJSON(m[1])
			if seen[u] || isSticker(u) {
				continue
			}
			seen[u] = true
			w, h := parseDimsFromURL(u)
			result.Media = append(result.Media, downloader.MediaItem{
				Quality: imageQualityLabel(u),
				URL:     u,
				Ext:     downloader.ExtOrDefault(u, "jpg"),
				Width:   w,
				Height:  h,
			})
		}
	}
	addAll(rePhotoImage.FindAllStringSubmatch(body, -1))
	addAll(reImageURI.FindAllStringSubmatch(body, -1))

	if len(result.Media) == 0 {
		if m := reOgImage.FindStringSubmatch(body); len(m) >= 2 {
			u := downloader.HTMLUnescape(m[1])
			if !isSticker(u) {
				w, h := parseDimsFromURL(u)
				result.Media = append(result.Media, downloader.MediaItem{
					Quality: imageQualityLabel(u),
					URL:     u,
					Ext:     downloader.ExtOrDefault(u, "jpg"),
					Width:   w,
					Height:  h,
				})
			}
		}
	}
}

// parseMetadata fills title, author, IDs, and thumbnail.
func parseMetadata(body string, result *downloader.Result) {
	if m := reOgTitle.FindStringSubmatch(body); len(m) >= 2 {
		result.Title = downloader.HTMLUnescape(m[1])
	}

	// Author: try multiple patterns (owner → actor/page → page_name → og:title prefix)
	if m := reOwnerName.FindStringSubmatch(body); len(m) >= 2 {
		result.Author = downloader.UnescapeJSON(m[1])
	}
	if result.Author == "" {
		if m := reActorName.FindStringSubmatch(body); len(m) >= 2 {
			result.Author = downloader.UnescapeJSON(m[1])
		}
	}
	if result.Author == "" {
		if m := rePageName.FindStringSubmatch(body); len(m) >= 2 {
			result.Author = downloader.UnescapeJSON(m[1])
		}
	}
	if result.Author == "" && result.Title != "" {
		// og:title often has format "engagement | caption | PageName"
		result.Author = extractAuthorFromTitle(result.Title)
	}

	// Clean title: strip engagement prefix and author suffix from og:title
	if result.Title != "" {
		result.Title = cleanTitle(result.Title, result.Author)
	}

	if m := reOwnerID.FindStringSubmatch(body); len(m) >= 2 {
		result.AuthorID = m[1]
	}

	// Post ID: try video_id → post_id → URL pattern
	if m := reVideoID.FindStringSubmatch(body); len(m) >= 2 {
		result.PostID = m[1]
	}
	if result.PostID == "" {
		if m := rePostID.FindStringSubmatch(body); len(m) >= 2 {
			result.PostID = m[1]
		}
	}
	if result.PostID == "" {
		if m := reStoryID.FindStringSubmatch(body); len(m) >= 2 {
			result.PostID = m[1]
		}
	}

	if result.Title == "" {
		if m := reOgDesc.FindStringSubmatch(body); len(m) >= 2 {
			result.Title = downloader.HTMLUnescape(m[1])
		}
	}
	if m := reOgImage.FindStringSubmatch(body); len(m) >= 2 {
		result.Thumbnail = downloader.HTMLUnescape(m[1])
	}
}

// parseStats fills engagement counts.
func parseStats(body string, result *downloader.Result) {
	if v := firstInt64(rePlayCount, body); v >= 0 {
		result.Engagement.Views = downloader.Int64Ptr(v)
	}
	if v := firstInt64(reReactCount, body); v >= 0 {
		result.Engagement.Likes = downloader.Int64Ptr(v)
	}
	if v := firstInt64(reCommentCnt, body); v >= 0 {
		result.Engagement.Comments = downloader.Int64Ptr(v)
	}
	if v := firstInt64(reShareCount, body); v >= 0 {
		result.Engagement.Shares = downloader.Int64Ptr(v)
	}
}

func firstInt(re interface{ FindStringSubmatch(string) []string }, body string) int {
	if m := re.FindStringSubmatch(body); len(m) >= 2 {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

func firstInt64(re interface{ FindStringSubmatch(string) []string }, body string) int64 {
	if m := re.FindStringSubmatch(body); len(m) >= 2 {
		if v, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			return v
		}
	}
	return -1
}

// extractAuthorFromTitle pulls the author name from og:title patterns like:
// "Author Name - some description"
// "Author Name | Facebook"
// "57K views · 4.4K reactions | caption text | PageName" (engagement | caption | author)
func extractAuthorFromTitle(title string) string {
	// Try " - " separator first (most common)
	if i := strings.Index(title, " - "); i > 0 && i < 60 {
		candidate := strings.TrimSpace(title[:i])
		if !looksLikeEngagement(candidate) {
			return candidate
		}
	}

	// Split by " | " and analyze segments
	parts := strings.Split(title, " | ")
	if len(parts) >= 3 {
		// Pattern: "engagement | caption | author"
		first := strings.TrimSpace(parts[0])
		last := strings.TrimSpace(parts[len(parts)-1])

		if looksLikeEngagement(first) && last != "" && !strings.EqualFold(last, "facebook") {
			return last
		}
	}
	if len(parts) == 2 {
		left := strings.TrimSpace(parts[0])
		right := strings.TrimSpace(parts[1])

		// If left is engagement, author is right
		if looksLikeEngagement(left) && right != "" && !strings.EqualFold(right, "facebook") {
			return right
		}
		// Otherwise author is left (unless it's "Facebook")
		if !strings.EqualFold(left, "facebook") && !looksLikeEngagement(left) {
			return left
		}
	}
	return ""
}

// looksLikeEngagement returns true if the string looks like engagement stats
// (e.g. "57K views · 4.4K reactions", "1.2M views", "100 likes").
func looksLikeEngagement(s string) bool {
	lower := strings.ToLower(s)
	engagementWords := []string{"view", "reaction", "like", "comment", "share", "follower"}
	for _, w := range engagementWords {
		if strings.Contains(lower, w) {
			return true
		}
	}
	// Pattern: starts with number and contains middot separator (e.g. "57K · 4.4K")
	if len(s) > 0 && s[0] >= '0' && s[0] <= '9' && strings.Contains(s, "·") {
		return true
	}
	return false
}

// cleanTitle strips engagement prefix and author suffix from og:title.
// Input: "57K views · 4.4K reactions | Mommy Ren caption... | Youmi侯"
// Output: "Mommy Ren caption..."
func cleanTitle(title, author string) string {
	parts := strings.Split(title, " | ")

	if len(parts) >= 3 {
		// Remove first part if engagement, remove last part if it matches author
		start := 0
		end := len(parts)

		if looksLikeEngagement(strings.TrimSpace(parts[0])) {
			start = 1
		}
		if author != "" && strings.TrimSpace(parts[end-1]) == author {
			end--
		}

		if start < end {
			cleaned := strings.Join(parts[start:end], " | ")
			return strings.TrimSpace(cleaned)
		}
	}

	if len(parts) == 2 {
		left := strings.TrimSpace(parts[0])
		right := strings.TrimSpace(parts[1])

		if looksLikeEngagement(left) {
			return right
		}
		if author != "" && right == author {
			return left
		}
	}

	return title
}
