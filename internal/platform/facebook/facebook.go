package facebook

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/platform/probe"
)

var (
	fbNumericRe               = regexp.MustCompile(`^\d+$`)
	fbQualityHeightPattern    = regexp.MustCompile(`(\d{3,4})p`)
	fbTitleViewsPattern       = regexp.MustCompile(`(?i)([0-9]+(?:[.,][0-9]+)?\s*[kmb]?)\s*views\b`)
	fbTitleLikesPattern       = regexp.MustCompile(`(?i)([0-9]+(?:[.,][0-9]+)?\s*[kmb]?)\s*(?:reactions?|likes?)\b`)
	fbTitleStatsPrefixRegex   = regexp.MustCompile(`(?i)^\s*(?:[0-9]+(?:[.,][0-9]+)?\s*[kmb]?\s*(?:views?|reactions?|likes?)\s*(?:·\s*)?)+\|\s*`)
	fbTitleSeparatorRegex     = regexp.MustCompile(`\s*([|·])\s*`)
	fbInlineThumbnailPatterns = []*regexp.Regexp{
		regexp.MustCompile(`"preferred_thumbnail":\{"uri":"(https:[^"]+)"`),
		regexp.MustCompile(`"(?:previewImage|story_thumbnail|poster_image)":\{"uri":"(https:[^"]+)"`),
		regexp.MustCompile(`"thumbnailImage":\{"uri":"(https:[^"]+)"`),
	}
	fbAuthorPatterns = []*regexp.Regexp{
		regexp.MustCompile(`"name":"([^"]+)","enable_reels_tab_deeplink":true`),
		regexp.MustCompile(`"owning_profile":\{"__typename":"(?:User|Page)","name":"([^"]+)"`),
		regexp.MustCompile(`"owner":\{"__typename":"(?:User|Page)"[^}]*"name":"([^"]+)"`),
	}
	fbStoryAuthorPatterns = []*regexp.Regexp{
		regexp.MustCompile(`"story_bucket_owner":\{"__typename":"(?:User|Page)"[^}]*"name":"([^"]+)"`),
		regexp.MustCompile(`"story_owner":\{[^}]*"name":"([^"]+)"`),
	}
	fbCreatedAtNumericPatterns = []*regexp.Regexp{
		regexp.MustCompile(`"creation_time":(\d{10,13})`),
		regexp.MustCompile(`"created_time":(\d{10,13})`),
		regexp.MustCompile(`"publish_time":(\d{10,13})`),
		regexp.MustCompile(`"creation_time":"(\d{10,13})"`),
		regexp.MustCompile(`"created_time":"(\d{10,13})"`),
		regexp.MustCompile(`"publish_time":"(\d{10,13})"`),
	}
	fbCreatedAtStringPatterns = []*regexp.Regexp{
		regexp.MustCompile(`"creation_time":"([^"]+)"`),
		regexp.MustCompile(`"created_time":"([^"]+)"`),
		regexp.MustCompile(`"publish_time":"([^"]+)"`),
	}
	likesRe = []*regexp.Regexp{
		regexp.MustCompile(`"reaction_count":\{"count":(\d+)`),
		regexp.MustCompile(`"reactors":\{"count":(\d+)`),
	}
	commentsRe = []*regexp.Regexp{
		regexp.MustCompile(`"comment_count":\{"total_count":(\d+)`),
		regexp.MustCompile(`"comments":\{"total_count":(\d+)`),
	}
	sharesRe = []*regexp.Regexp{
		regexp.MustCompile(`"share_count":\{"count":(\d+)`),
		regexp.MustCompile(`"reshares":\{"count":(\d+)`),
	}
	viewsRe = []*regexp.Regexp{
		regexp.MustCompile(`"video_view_count":(\d+)`),
		regexp.MustCompile(`"play_count":(\d+)`),
		regexp.MustCompile(`"view_count":(\d+)`),
	}
)

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type Extractor struct{ client HTTPDoer }

type fbMetadata struct {
	Title       string
	Author      string
	Description string
	CreatedAt   string
	Thumbnail   string
	Views       int64
	Likes       int64
	Comments    int64
	Shares      int64
}

type rawFormat struct {
	Quality string
	URL     string
}

const facebookUserAgent = "Mozilla/5.0 (iPad; CPU OS 16_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/16.0 Mobile/15E148 Safari/604.1"

func NewExtractor(client HTTPDoer) *Extractor {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Extractor{client: client}
}

func Match(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return strings.Contains(host, "facebook.com") || strings.Contains(host, "fb.watch") || strings.Contains(host, "fb.me")
}

func (e *Extractor) Match(rawURL string) bool { return Match(rawURL) }

func (e *Extractor) Extract(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	html, finalURL, err := e.fetch(rawURL, opts, ctx)
	if err != nil {
		return nil, err
	}
	if err := e.checkLoginRequired(html); err != nil {
		return nil, err
	}
	metadata := e.extractMetadata(html, finalURL)
	formats := e.extractFormats(html)
	if isFacebookStoryURL(finalURL) {
		formats = preferStoryFormats(formats)
	}
	if len(formats) == 0 {
		return nil, extract.WrapCode(extract.KindExtractionFailed, "selector_empty_result", "no media found on facebook page", false, nil)
	}
	mediaItems := buildMediaItems(ctx, e.client, formats, metadata, finalURL)
	contentType := "post"
	if isFacebookStoryURL(finalURL) {
		contentType = "post"
	} else if len(mediaItems) == 1 && mediaItems[0].Type == "video" {
		contentType = "video"
	} else if len(mediaItems) == 1 && mediaItems[0].Type == "image" {
		contentType = "image"
	}
	return &extract.Result{SourceURL: rawURL, Platform: "facebook", ExtractProfile: "native", ContentType: contentType, Visibility: "public", Title: metadata.Title, Author: extract.Author{Name: metadata.Author}, Engagement: extract.Engagement{Views: metadata.Views, Likes: metadata.Likes, Comments: metadata.Comments, Shares: metadata.Shares}, FileSizeBytes: totalFacebookMediaSize(mediaItems), Media: mediaItems}, nil
}

func buildMediaItems(ctx context.Context, client HTTPDoer, formats []rawFormat, metadata fbMetadata, finalURL string) []extract.MediaItem {
	if len(formats) == 0 {
		return nil
	}
	allImages := true
	for _, format := range formats {
		if looksLikeVideoURL(format.URL) {
			allImages = false
			break
		}
	}
	if allImages {
		items := make([]extract.MediaItem, 0, len(formats))
		for i, format := range formats {
			container, mimeType := containerMime(format.URL)
			urlValue := unescapeURL(format.URL)
			size := probe.SizeWithDoer(ctx, client, urlValue, map[string]string{"Referer": finalURL, "User-Agent": facebookUserAgent})
			thumbnail := strings.TrimSpace(metadata.Thumbnail)
			if thumbnail == "" {
				thumbnail = urlValue
			}
			items = append(items, extract.MediaItem{Index: i, Type: "image", ThumbnailURL: thumbnail, FileSizeBytes: size, Sources: []extract.MediaSource{{Quality: strings.TrimSpace(format.Quality), URL: urlValue, Referer: finalURL, Origin: sourceOrigin(finalURL), MIMEType: mimeType, Protocol: protocolForFBURL(format.URL), Container: container, FileSizeBytes: size}}})
		}
		return items
	}
	media := extract.MediaItem{Index: 0, Type: "video", ThumbnailURL: metadata.Thumbnail, Sources: make([]extract.MediaSource, 0, len(formats))}
	for _, format := range formats {
		container, mimeType := containerMime(format.URL)
		urlValue := unescapeURL(format.URL)
		size := probe.SizeWithDoer(ctx, client, urlValue, map[string]string{"Referer": finalURL, "User-Agent": facebookUserAgent})
		media.FileSizeBytes += size
		media.Sources = append(media.Sources, extract.MediaSource{Quality: strings.TrimSpace(format.Quality), URL: urlValue, Referer: finalURL, Origin: sourceOrigin(finalURL), MIMEType: mimeType, Protocol: protocolForFBURL(format.URL), Container: container, FileSizeBytes: size, HasAudio: true, HasVideo: true, IsProgressive: container == "mp4"})
	}
	return []extract.MediaItem{media}
}

func totalFacebookMediaSize(items []extract.MediaItem) int64 {
	var total int64
	for _, item := range items {
		total += item.FileSizeBytes
	}
	return total
}

func (e *Extractor) fetch(rawURL string, opts extract.ExtractOptions, ctx context.Context) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", facebookUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if opts.UseAuth && opts.CookieHeader != "" {
		req.Header.Set("Cookie", opts.CookieHeader)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return "", "", extract.Wrap(extract.KindUpstreamFailure, "facebook upstream request failed", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", "", err
	}
	finalURL := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = strings.TrimSpace(resp.Request.URL.String())
	}
	if finalURL == "" {
		finalURL = rawURL
	}
	return string(body), finalURL, nil
}

func (e *Extractor) checkLoginRequired(html string) error {
	lowerHTML := strings.ToLower(html)
	hasMedia := strings.Contains(html, "browser_native_hd_url") || strings.Contains(html, "browser_native_sd_url") || strings.Contains(html, "playable_url") || strings.Contains(html, "progressive_url") || strings.Contains(html, "all_subattachments") || strings.Contains(html, "viewer_image") || strings.Contains(html, "photo_image") || strings.Contains(html, "preferred_thumbnail") || strings.Contains(html, "story_thumbnail") || strings.Contains(html, "previewImage") || strings.Contains(html, "dash_manifest") || strings.Contains(html, "hd_src") || strings.Contains(html, "sd_src") || strings.Contains(html, "video_url")
	hasLogin := strings.Contains(lowerHTML, "login_form") || strings.Contains(lowerHTML, "log in to facebook") || strings.Contains(lowerHTML, "log in to continue") || strings.Contains(lowerHTML, "loginbutton") || strings.Contains(lowerHTML, "login.php")
	isSmallPage := len(html) < 100000
	isLoginRedirect := strings.Contains(lowerHTML, "/login/") || strings.Contains(lowerHTML, "login.php") || strings.Contains(lowerHTML, "next="+url.QueryEscape("/login"))
	if !hasMedia {
		for _, pattern := range []string{"content isn't available", "this content isn't available", "content unavailable", "only visible to friends", "you can't view this", "this content is private", "content is only visible"} {
			if strings.Contains(lowerHTML, pattern) {
				return extract.WrapCode(extract.KindExtractionFailed, "content_unavailable", "content isn't available", false, nil)
			}
		}
		for _, pattern := range []string{"page not found", "this page isn't available", "the link may be broken", "removed or expired", "link has expired"} {
			if strings.Contains(lowerHTML, pattern) {
				return extract.WrapCode(extract.KindExtractionFailed, "content_unavailable", "content isn't available", false, nil)
			}
		}
	}
	if !hasMedia && hasLogin && (isSmallPage || isLoginRedirect) {
		return extract.Wrap(extract.KindAuthRequired, "authentication is required", fmt.Errorf("login required to access this content"))
	}
	for _, pattern := range []string{"age_restricted", "age restricted", "you must be 18", "you must be at least", "adult content", `"gating_type":"age_gating"`} {
		if strings.Contains(lowerHTML, pattern) {
			return extract.WrapCode(extract.KindAuthRequired, "age_restricted", "authentication is required", false, nil)
		}
	}
	return nil
}

func (e *Extractor) extractMetadata(html, finalURL string) fbMetadata {
	m := fbMetadata{}
	isStory := isFacebookStoryURL(finalURL)
	titleRe := regexp.MustCompile(`<meta[^>]+property="og:title"[^>]+content="([^"]+)"`)
	descRe := regexp.MustCompile(`<meta[^>]+property="og:description"[^>]+content="([^"]+)"`)
	thumbRe := regexp.MustCompile(`<meta[^>]+property="og:image"[^>]+content="([^"]+)"`)
	if x := titleRe.FindStringSubmatch(html); len(x) > 1 {
		m.Title = normalizeTextField(x[1])
	}
	if x := descRe.FindStringSubmatch(html); len(x) > 1 {
		m.Description = normalizeTextField(x[1])
	}
	if x := thumbRe.FindStringSubmatch(html); len(x) > 1 {
		m.Thumbnail = unescapeURL(x[1])
	}
	if m.Thumbnail == "" {
		m.Thumbnail = extractInlineThumbnail(html)
	}
	if isStory {
		m.Author = extractFirstAuthor(html, fbStoryAuthorPatterns, isUsableStoryAuthor)
		if m.Author == "" {
			m.Author = extractStoryAuthorFromURL(finalURL)
		}
	}
	if m.Author == "" {
		m.Author = extractFirstAuthor(html, fbAuthorPatterns, isUsableGenericAuthor)
	}
	for _, re := range likesRe {
		if x := re.FindStringSubmatch(html); len(x) > 1 {
			m.Likes = parseEngagement(x[1])
			break
		}
	}
	for _, re := range commentsRe {
		if x := re.FindStringSubmatch(html); len(x) > 1 {
			m.Comments = parseEngagement(x[1])
			break
		}
	}
	for _, re := range sharesRe {
		if x := re.FindStringSubmatch(html); len(x) > 1 {
			m.Shares = parseEngagement(x[1])
			break
		}
	}
	for _, re := range viewsRe {
		if x := re.FindStringSubmatch(html); len(x) > 1 {
			m.Views = parseEngagement(x[1])
			break
		}
	}
	if m.Views == 0 || m.Likes == 0 {
		for _, text := range []string{m.Title, m.Description} {
			views, likes := parseStatsFromTitleLikeText(text)
			if m.Views == 0 {
				m.Views = views
			}
			if m.Likes == 0 {
				m.Likes = likes
			}
			if m.Views > 0 && m.Likes > 0 {
				break
			}
		}
	}
	m.Title = cleanFacebookTitle(m.Title, m.Author)
	m.CreatedAt = extractCreatedAt(html)
	if isStory && strings.TrimSpace(m.Title) == "" && strings.TrimSpace(m.Description) == "" {
		m.Title = "story"
	}
	return m
}

func (e *Extractor) extractFormats(html string) []rawFormat {
	formats := []rawFormat{}
	seenByURL := map[string]bool{}
	seenByCanonical := map[string]bool{}
	addFormat := func(quality, raw string) {
		quality = strings.TrimSpace(quality)
		if quality == "" {
			quality = "Original"
		}
		raw = unescapeURL(raw)
		if raw == "" {
			return
		}
		canonicalKey := normalizeQualityForDedup(quality) + "|" + canonicalURLForDedup(raw)
		if seenByURL[raw] || seenByCanonical[canonicalKey] {
			return
		}
		seenByURL[raw] = true
		seenByCanonical[canonicalKey] = true
		formats = append(formats, rawFormat{Quality: quality, URL: raw})
	}
	for _, pair := range []struct{ quality, pattern string }{
		{"HD", `"browser_native_hd_url":"(https:[^"]+)"`},
		{"SD", `"browser_native_sd_url":"(https:[^"]+)"`},
		{"HD", `"playable_url_quality_hd":"(https:[^"]+)"`},
		{"SD", `"playable_url":"(https:[^"]+)"`},
		{"HD", `"hd_src":"(https:[^"]+)"`},
		{"SD", `"sd_src":"(https:[^"]+)"`},
		{"Original", `"viewer_image":\{"height":\d+,"width":\d+,"uri":"(https:[^"]+)"`},
		{"Original", `"photo_image":\{"uri":"(https:[^"]+)"`},
		{"Original", `"preferred_thumbnail":\{"uri":"(https:[^"]+)"`},
		{"Original", `"(?:previewImage|story_thumbnail|poster_image)":\{"uri":"(https:[^"]+)"`},
	} {
		for _, match := range regexp.MustCompile(pair.pattern).FindAllStringSubmatch(html, -1) {
			if len(match) > 1 {
				addFormat(pair.quality, match[1])
			}
		}
	}
	qualityPattern := regexp.MustCompile(`"progressive_url":"(https:[^"]+\.mp4[^"]*)","failure_reason":null,"metadata":\{"quality":"(HD|SD)"\}`)
	for _, match := range qualityPattern.FindAllStringSubmatch(html, -1) {
		if len(match) > 2 {
			addFormat(match[2], match[1])
		}
	}
	genericPattern := regexp.MustCompile(`"progressive_url":"(https:[^"]+\.mp4[^"]*)"`)
	for _, match := range genericPattern.FindAllStringSubmatch(html, -1) {
		if len(match) > 1 {
			addFormat("HD", match[1])
		}
	}
	dashPattern := regexp.MustCompile(`"height":(\d+)[^}]*?"base_url":"(https:[^"]+\.mp4[^"]*)"`)
	for _, match := range dashPattern.FindAllStringSubmatch(html, -1) {
		if len(match) > 2 {
			addFormat(match[1]+"p", match[2])
		}
	}
	if len(formats) == 0 {
		subPattern := regexp.MustCompile(`"all_subattachments":\{[^}]*"nodes":\[(.+?)\]\}`)
		if subMatch := subPattern.FindStringSubmatch(html); len(subMatch) > 1 {
			uriPattern := regexp.MustCompile(`"uri":"(https:[^"]+)"`)
			for i, match := range uriPattern.FindAllStringSubmatch(subMatch[1], -1) {
				if len(match) > 1 {
					addFormat(fmt.Sprintf("Image %d", i+1), match[1])
				}
			}
		}
	}
	return formats
}

func preferStoryFormats(formats []rawFormat) []rawFormat {
	if len(formats) <= 1 {
		return formats
	}
	highestIdx, highestScore, lowestIdx, lowestScore := -1, -1, -1, int(^uint(0)>>1)
	for i, f := range formats {
		score := storyQualityScore(f.Quality)
		if score >= 720 && score > highestScore {
			highestScore = score
			highestIdx = i
		}
		if score > 0 && score < lowestScore {
			lowestScore = score
			lowestIdx = i
		}
	}
	if highestIdx >= 0 {
		return []rawFormat{formats[highestIdx]}
	}
	if lowestIdx >= 0 {
		return []rawFormat{formats[lowestIdx]}
	}
	return []rawFormat{formats[0]}
}

func storyQualityScore(quality string) int {
	q := strings.ToLower(strings.TrimSpace(quality))
	if q == "" {
		return 0
	}
	if match := fbQualityHeightPattern.FindStringSubmatch(q); len(match) > 1 {
		if n, err := strconv.Atoi(match[1]); err == nil {
			return n
		}
	}
	switch {
	case strings.Contains(q, "4k"), strings.Contains(q, "uhd"):
		return 2160
	case strings.Contains(q, "2k"), strings.Contains(q, "qhd"):
		return 1440
	case strings.Contains(q, "fhd"), strings.Contains(q, "full hd"), strings.Contains(q, "1080"):
		return 1080
	case strings.Contains(q, "hd"):
		return 720
	case strings.Contains(q, "sd"):
		return 480
	case strings.Contains(q, "ld"), strings.Contains(q, "low"):
		return 360
	case strings.Contains(q, "original"):
		return 1080
	default:
		return 0
	}
}

func extractInlineThumbnail(htmlStr string) string {
	for _, pattern := range fbInlineThumbnailPatterns {
		if match := pattern.FindStringSubmatch(htmlStr); len(match) > 1 {
			thumb := strings.TrimSpace(unescapeURL(match[1]))
			if thumb != "" {
				return thumb
			}
		}
	}
	return ""
}

func normalizeQualityForDedup(quality string) string {
	q := strings.ToUpper(strings.TrimSpace(quality))
	if q == "" {
		return "ORIGINAL"
	}
	return q
}

func canonicalURLForDedup(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || strings.TrimSpace(parsed.Host) == "" {
		return strings.TrimSpace(raw)
	}
	return strings.ToLower(parsed.Host) + parsed.EscapedPath()
}

func unescapeURL(raw string) string {
	value := raw
	replacements := map[string]string{`\/`: `/`, `\u003A`: `:`, `\u002F`: `/`, `\u003B`: `;`, `\u003D`: `=`, `\u0026`: `&`, `\u003F`: `?`, `\u0025`: `%`, `\u0023`: `#`, `\u0024`: `$`, `\u0040`: `@`, `&quot;`: `"`, `&amp;`: `&`, `&lt;`: `<`, `&gt;`: `>`, `&#x3D;`: `=`, `&#x2F;`: `/`}
	for old, newValue := range replacements {
		value = strings.ReplaceAll(value, old, newValue)
	}
	return value
}

func normalizeTextField(raw string) string {
	value := strings.TrimSpace(raw)
	value = unescapeHTML(value)
	value = decodeJSONStringEscapes(value)
	return strings.TrimSpace(value)
}

func parseEngagement(raw string) int64 {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, ",", ""), " ", ""))
	if s == "" {
		return 0
	}
	re := regexp.MustCompile(`(?i)([0-9]+(?:\.[0-9]+)?)([kmb]?)`)
	match := re.FindStringSubmatch(s)
	if len(match) < 2 {
		return 0
	}
	f, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0
	}
	switch strings.ToUpper(match[2]) {
	case "K":
		f *= 1_000
	case "M":
		f *= 1_000_000
	case "B":
		f *= 1_000_000_000
	}
	return int64(f)
}

func parseStatsFromTitleLikeText(text string) (int64, int64) {
	views := int64(0)
	likes := int64(0)
	if match := fbTitleViewsPattern.FindStringSubmatch(text); len(match) > 1 {
		views = parseEngagement(strings.ReplaceAll(match[1], ",", ""))
	}
	if match := fbTitleLikesPattern.FindStringSubmatch(text); len(match) > 1 {
		likes = parseEngagement(strings.ReplaceAll(match[1], ",", ""))
	}
	return views, likes
}

func cleanFacebookTitle(title, author string) string {
	clean := strings.TrimSpace(title)
	if clean == "" {
		return ""
	}
	clean = fbTitleSeparatorRegex.ReplaceAllString(clean, ` $1 `)
	clean = strings.Join(strings.Fields(clean), " ")
	clean = fbTitleStatsPrefixRegex.ReplaceAllString(clean, "")
	clean = strings.TrimSpace(clean)
	if author != "" {
		if idx := strings.LastIndex(clean, "|"); idx >= 0 {
			suffix := strings.TrimSpace(clean[idx+1:])
			if suffix != "" && strings.EqualFold(suffix, strings.TrimSpace(author)) {
				clean = strings.TrimSpace(clean[:idx])
			}
		}
	}
	clean = fbTitleSeparatorRegex.ReplaceAllString(clean, ` $1 `)
	clean = strings.Join(strings.Fields(clean), " ")
	return strings.TrimSpace(clean)
}

func extractFirstAuthor(htmlStr string, patterns []*regexp.Regexp, validator func(string) bool) string {
	for _, pattern := range patterns {
		if match := pattern.FindStringSubmatch(htmlStr); len(match) > 1 {
			author := normalizeTextField(match[1])
			if validator(author) {
				return author
			}
		}
	}
	return ""
}

func isUsableGenericAuthor(author string) bool {
	a := strings.TrimSpace(author)
	return a != "" && !strings.EqualFold(a, "facebook")
}

func isUsableStoryAuthor(author string) bool {
	a := strings.TrimSpace(author)
	if a == "" {
		return false
	}
	lower := strings.ToLower(a)
	if lower == "facebook" || lower == "story" || lower == "stories" || lower == "profile.php" || lower == "permalink" || lower == "watch" {
		return false
	}
	return !fbNumericRe.MatchString(lower)
}

func extractStoryAuthorFromURL(finalURL string) string {
	u, err := url.Parse(finalURL)
	if err != nil {
		return ""
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 0; i < len(segments); i++ {
		if strings.EqualFold(segments[i], "stories") && i+1 < len(segments) {
			candidate, unescapeErr := url.PathUnescape(strings.TrimSpace(segments[i+1]))
			if unescapeErr != nil {
				candidate = strings.TrimSpace(segments[i+1])
			}
			if isUsableStoryAuthor(candidate) {
				return normalizeTextField(candidate)
			}
		}
	}
	return ""
}

func extractCreatedAt(htmlStr string) string {
	for _, pattern := range fbCreatedAtNumericPatterns {
		if match := pattern.FindStringSubmatch(htmlStr); len(match) > 1 {
			if ts := normalizeCreatedAt(match[1]); ts != "" {
				return ts
			}
		}
	}
	for _, pattern := range fbCreatedAtStringPatterns {
		if match := pattern.FindStringSubmatch(htmlStr); len(match) > 1 {
			if ts := normalizeCreatedAt(match[1]); ts != "" {
				return ts
			}
		}
	}
	return ""
}

func normalizeCreatedAt(raw string) string {
	v := strings.TrimSpace(unescapeHTML(raw))
	if v == "" {
		return ""
	}
	if fbNumericRe.MatchString(v) {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return ""
		}
		if len(v) >= 13 {
			n /= 1000
		}
		if n <= 0 {
			return ""
		}
		return time.Unix(n, 0).UTC().Format(time.RFC3339)
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05-0700", "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, v); err == nil {
			return parsed.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func unescapeHTML(raw string) string {
	value := html.UnescapeString(raw)
	hexPattern := regexp.MustCompile(`&#x([0-9a-fA-F]+);`)
	value = hexPattern.ReplaceAllStringFunc(value, func(match string) string {
		hexStr := match[3 : len(match)-1]
		if code, err := strconv.ParseInt(hexStr, 16, 32); err == nil {
			return string(rune(code))
		}
		return match
	})
	decPattern := regexp.MustCompile(`&#(\d+);`)
	value = decPattern.ReplaceAllStringFunc(value, func(match string) string {
		decStr := match[2 : len(match)-1]
		if code, err := strconv.ParseInt(decStr, 10, 32); err == nil {
			return string(rune(code))
		}
		return match
	})
	return value
}

func decodeJSONStringEscapes(raw string) string {
	if raw == "" || !strings.Contains(raw, `\`) {
		return raw
	}
	quoted := `"` + strings.ReplaceAll(raw, `"`, `\\"`) + `"`
	decoded, err := strconv.Unquote(quoted)
	if err != nil {
		return raw
	}
	return decoded
}

func isFacebookStoryURL(urlStr string) bool {
	return strings.Contains(strings.ToLower(urlStr), "/stories/")
}

func sourceOrigin(rawURL string) string {
	p, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || p.Scheme == "" || p.Host == "" {
		return ""
	}
	return p.Scheme + "://" + p.Host
}

func looksLikeVideoURL(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.Contains(lower, ".mp4") || strings.Contains(lower, ".m3u8") || strings.Contains(lower, "video")
}

func containerMime(rawURL string) (string, string) {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	switch {
	case strings.Contains(lower, ".m3u8"):
		return "m3u8", "application/vnd.apple.mpegurl"
	case strings.Contains(lower, ".mp4"):
		return "mp4", "video/mp4"
	case strings.Contains(lower, ".png"):
		return "png", "image/png"
	case strings.Contains(lower, ".webp"):
		return "webp", "image/webp"
	default:
		return "jpg", "image/jpeg"
	}
}

func protocolForFBURL(rawURL string) string {
	if strings.Contains(strings.ToLower(strings.TrimSpace(rawURL)), ".m3u8") {
		return "m3u8_native"
	}
	return "https"
}
