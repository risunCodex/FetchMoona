package facebook

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/outbound"
	"fetchmoona/internal/httputil"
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

// Extractor extracts media from Facebook posts and videos.
type Extractor struct{ client httputil.Doer }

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
	Index     int
	Quality   string
	Type      string
	URL       string
	Thumbnail string
	Width     int
	Height    int
}

const facebookUserAgent = "Mozilla/5.0 (iPad; CPU OS 17_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Mobile/15E148 Safari/604.1"

// NewExtractor creates a new Facebook extractor with the given HTTP client.
func NewExtractor(client httputil.Doer) *Extractor {
	if client == nil {
		client = outbound.NewDefaultHTTPClient()
	}
	return &Extractor{client: client}
}

// Match returns true if the URL is a valid Facebook URL.
func Match(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return strings.Contains(host, "facebook.com") || strings.Contains(host, "fb.watch") || strings.Contains(host, "fb.me")
}

func (e *Extractor) Match(rawURL string) bool { return Match(rawURL) }

// Extract extracts media metadata from a Facebook URL.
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
	fbType := detectFBContentType(finalURL)
	formats := e.extractFormatsForContent(html, finalURL, fbType)
	if len(formats) == 0 {
		return nil, extract.WrapCode(extract.KindExtractionFailed, extract.ErrCodeNoMedia, extract.ErrMsgNoMediaFound, false, nil)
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
	return extract.NewResultBuilder(rawURL, "facebook", "native").
		ContentType(contentType).
		Title(metadata.Title).
		Author(metadata.Author, "").
		Engagement(metadata.Views, metadata.Likes, metadata.Comments, metadata.Shares, 0).
		Media(mediaItems).
		Build(), nil
}

func buildMediaItems(ctx context.Context, client httputil.Doer, formats []rawFormat, metadata fbMetadata, finalURL string) []extract.MediaItem {
	if len(formats) == 0 {
		return nil
	}
	sizes := probeFormatSizes(ctx, client, formats, finalURL)
	itemsByIndex := map[int]*extract.MediaItem{}
	order := []int{}
	for _, format := range formats {
		formatType := strings.TrimSpace(format.Type)
		if formatType == "" {
			if looksLikeVideoURL(format.URL) {
				formatType = "video"
			} else {
				formatType = "image"
			}
		}
		container, mimeType := extract.ContainerAndMIMEFromURL(format.URL)
		urlValue := unescapeURL(format.URL)
		if urlValue == "" {
			continue
		}
		idx := format.Index
		if _, ok := itemsByIndex[idx]; !ok {
			thumbnail := strings.TrimSpace(format.Thumbnail)
			if thumbnail == "" {
				thumbnail = strings.TrimSpace(metadata.Thumbnail)
			}
			if thumbnail == "" && formatType == "image" {
				thumbnail = urlValue
			}
			itemsByIndex[idx] = &extract.MediaItem{Index: idx, Type: formatType, ThumbnailURL: thumbnail, Sources: []extract.MediaSource{}}
			order = append(order, idx)
		}
		size := sizes[urlValue]
		item := itemsByIndex[idx]
		item.FileSizeBytes += size
		item.Sources = append(item.Sources, extract.MediaSource{Quality: strings.TrimSpace(format.Quality), URL: urlValue, Referer: finalURL, Origin: extract.SourceOrigin(finalURL), MIMEType: mimeType, Protocol: protocolForFBURL(format.URL), Container: container, FileSizeBytes: size, Width: format.Width, Height: format.Height, HasAudio: formatType == "video", HasVideo: formatType == "video", IsProgressive: formatType == "video" && container == "mp4"})
	}
	items := make([]extract.MediaItem, 0, len(order))
	for _, idx := range order {
		if item := itemsByIndex[idx]; item != nil && len(item.Sources) > 0 {
			items = append(items, *item)
		}
	}
	return items
}

func probeFormatSizes(ctx context.Context, client httputil.Doer, formats []rawFormat, finalURL string) map[string]int64 {
	if client == nil || len(formats) == 0 {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	sizes := make(map[string]int64, len(formats))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, format := range formats {
		urlValue := unescapeURL(format.URL)
		if urlValue == "" {
			continue
		}
		wg.Add(1)
		go func(raw string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-probeCtx.Done():
				return
			}
			size := httputil.SizeWithDoer(probeCtx, client, raw, map[string]string{"Referer": finalURL, "User-Agent": facebookUserAgent})
			if size > 0 {
				mu.Lock()
				sizes[raw] = size
				mu.Unlock()
			}
		}(urlValue)
	}
	wg.Wait()
	return sizes
}

func (e *Extractor) fetch(rawURL string, opts extract.ExtractOptions, ctx context.Context) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", facebookUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Referer", "https://web.facebook.com/")
	req.Header.Set("Origin", "https://web.facebook.com")
	req.Header.Set("DNT", "1")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	if opts.UseAuth && opts.CookieHeader != "" {
		req.Header.Set("Cookie", opts.CookieHeader)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return "", "", extract.Wrap(extract.KindUpstreamFailure, extract.ErrMsgUpstreamFailure, err)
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
		return extract.Wrap(extract.KindAuthRequired, extract.ErrMsgAuthRequired, fmt.Errorf("login required to access this content"))
	}
	for _, pattern := range []string{"age_restricted", "age restricted", "you must be 18", "you must be at least", "adult content", `"gating_type":"age_gating"`} {
		if strings.Contains(lowerHTML, pattern) {
			return extract.WrapCode(extract.KindAuthRequired, "age_restricted", extract.ErrMsgAuthRequired, false, nil)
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
			m.Likes = extract.ParseHumanInt(x[1])
			break
		}
	}
	for _, re := range commentsRe {
		if x := re.FindStringSubmatch(html); len(x) > 1 {
			m.Comments = extract.ParseHumanInt(x[1])
			break
		}
	}
	for _, re := range sharesRe {
		if x := re.FindStringSubmatch(html); len(x) > 1 {
			m.Shares = extract.ParseHumanInt(x[1])
			break
		}
	}
	for _, re := range viewsRe {
		if x := re.FindStringSubmatch(html); len(x) > 1 {
			m.Views = extract.ParseHumanInt(x[1])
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

func (e *Extractor) extractFormatsForContent(html, finalURL string, contentType fbContentType) []rawFormat {
	seen := map[string]bool{}
	switch contentType {
	case fbContentStory:
		return e.extractStoryFormats(html, seen)
	case fbContentVideo, fbContentReel:
		target := findFBTargetBlock(html, extractFBVideoID(finalURL), contentType)
		formats := e.extractVideoFormats(target, seen)
		if len(formats) > 0 {
			return formats
		}
		return e.extractImageFormats(html, seen, extractFBPostID(finalURL))
	case fbContentPost, fbContentGroup, fbContentUnknown:
		postID := extractFBPostID(finalURL)
		if strings.Contains(html, "all_subattachments") || strings.Contains(html, "viewer_image") || strings.Contains(html, "photo_image") {
			formats := e.extractImageFormats(html, seen, postID)
			if len(formats) > 0 {
				return formats
			}
		}
		target := findFBTargetBlock(html, postID, contentType)
		formats := e.extractVideoFormats(target, seen)
		if len(formats) > 0 {
			return formats
		}
		return e.extractImageFormats(html, seen, postID)
	default:
		return e.extractFormats(html)
	}
}

func (e *Extractor) extractVideoFormats(fragment string, seenByURL map[string]bool) []rawFormat {
	formats := []rawFormat{}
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
		formats = append(formats, rawFormat{Index: 0, Quality: quality, Type: "video", URL: raw})
	}
	for _, pair := range []struct{ quality, pattern string }{
		{"HD", `"browser_native_hd_url":"(https:[^"]+)"`},
		{"SD", `"browser_native_sd_url":"(https:[^"]+)"`},
		{"HD", `"playable_url_quality_hd":"(https:[^"]+)"`},
		{"SD", `"playable_url":"(https:[^"]+)"`},
		{"HD", `"hd_src":"(https:[^"]+)"`},
		{"SD", `"sd_src":"(https:[^"]+)"`},
	} {
		for _, match := range regexp.MustCompile(pair.pattern).FindAllStringSubmatch(fragment, -1) {
			if len(match) > 1 {
				addFormat(pair.quality, match[1])
			}
		}
	}
	qualityPattern := regexp.MustCompile(`"progressive_url":"(https:[^"]+\.mp4[^"]*)","failure_reason":null,"metadata":\{"quality":"(HD|SD)"\}`)
	for _, match := range qualityPattern.FindAllStringSubmatch(fragment, -1) {
		if len(match) > 2 {
			addFormat(match[2], match[1])
		}
	}
	genericPattern := regexp.MustCompile(`"progressive_url":"(https:[^"]+\.mp4[^"]*)"`)
	for _, match := range genericPattern.FindAllStringSubmatch(fragment, -1) {
		if len(match) > 1 {
			addFormat("HD", match[1])
		}
	}
	dashPattern := regexp.MustCompile(`"height":(\d+)[^}]*?"base_url":"(https:[^"]+\.mp4[^"]*)"`)
	for _, match := range dashPattern.FindAllStringSubmatch(fragment, -1) {
		if len(match) > 2 {
			addFormat(match[1]+"p", match[2])
		}
	}
	return formats
}

func (e *Extractor) extractImageFormats(html string, seenByURL map[string]bool, targetPostID string) []rawFormat {
	formats := []rawFormat{}
	seenPaths := map[string]bool{}
	addImage := func(raw string, width, height int) {
		raw = unescapeURL(raw)
		if raw == "" || !isValidFBImageURL(raw) || isSkipFBImage(raw) {
			return
		}
		path := canonicalURLForDedup(raw)
		if seenByURL[raw] || seenPaths[path] {
			return
		}
		seenByURL[raw] = true
		seenPaths[path] = true
		formats = append(formats, rawFormat{Index: len(formats), Quality: "Original", Type: "image", URL: raw, Thumbnail: raw, Width: width, Height: height})
	}
	block := findFBTargetBlock(html, targetPostID, fbContentPost)
	if subBlock := extractFBSubattachmentsBlock(block); subBlock != "" {
		viewerPattern := regexp.MustCompile(`"viewer_image":\{"height":(\d+),"width":(\d+),"uri":"(https:[^"]+)"`)
		for _, match := range viewerPattern.FindAllStringSubmatch(subBlock, -1) {
			if len(match) > 3 {
				height, _ := strconv.Atoi(match[1])
				width, _ := strconv.Atoi(match[2])
				addImage(match[3], width, height)
			}
		}
		if len(formats) > 0 {
			return formats
		}
		uriPattern := regexp.MustCompile(`"uri":"(https:[^"]+)"`)
		for _, match := range uriPattern.FindAllStringSubmatch(subBlock, -1) {
			if len(match) > 1 {
				addImage(match[1], 0, 0)
			}
		}
		if len(formats) > 0 {
			return formats
		}
	}
	viewerPattern := regexp.MustCompile(`"viewer_image":\{"height":(\d+),"width":(\d+),"uri":"(https:[^"]+)"`)
	for _, match := range viewerPattern.FindAllStringSubmatch(block, -1) {
		if len(match) > 3 {
			height, _ := strconv.Atoi(match[1])
			width, _ := strconv.Atoi(match[2])
			if height >= 400 && width >= 400 {
				addImage(match[3], width, height)
			}
		}
	}
	if len(formats) > 0 {
		return formats
	}
	for _, pattern := range []*regexp.Regexp{
		regexp.MustCompile(`"photo_image":\{"uri":"(https:[^"]+)"`),
		regexp.MustCompile(`<link[^>]+rel="preload"[^>]+href="(https:\/\/scontent[^"]+)"`),
		regexp.MustCompile(`"image":\{"uri":"(https:[^"]+t39\.30808[^"]+)"`),
		regexp.MustCompile(`https:\/\/scontent[^"'\s<>\\]+t39\.30808-6[^"'\s<>\\]+`),
	} {
		for _, match := range pattern.FindAllStringSubmatch(block, -1) {
			if len(match) > 1 {
				addImage(match[1], 0, 0)
			} else if len(match) > 0 {
				addImage(match[0], 0, 0)
			}
		}
		if len(formats) > 0 {
			return formats
		}
	}
	return formats
}

func (e *Extractor) extractStoryFormats(html string, seenByURL map[string]bool) []rawFormat {
	formats := []rawFormat{}
	thumbs := extractFBStoryThumbnails(html)
	add := func(index int, quality, formatType, raw, thumbnail string) {
		raw = unescapeURL(raw)
		if raw == "" || seenByURL[raw] {
			return
		}
		seenByURL[raw] = true
		formats = append(formats, rawFormat{Index: index, Quality: quality, Type: formatType, URL: raw, Thumbnail: thumbnail})
	}
	qualityPattern := regexp.MustCompile(`"progressive_url":"(https:[^"]+\.mp4[^"]*)","failure_reason":null,"metadata":\{"quality":"(HD|SD)"\}`)
	pairs := qualityPattern.FindAllStringSubmatch(html, -1)
	if len(pairs) > 0 {
		for i, match := range pairs {
			if len(match) > 2 {
				add(i/2, match[2], "video", match[1], thumbnailAt(thumbs, i/2))
			}
		}
		return formats
	}
	fallbackPattern := regexp.MustCompile(`"progressive_url":"(https:[^"]+\.mp4[^"]*)"`)
	for i, match := range fallbackPattern.FindAllStringSubmatch(html, -1) {
		if len(match) > 1 {
			quality := "SD"
			if strings.Contains(strings.ToLower(match[1]), "hd") || strings.Contains(match[1], "720") || strings.Contains(match[1], "1080") {
				quality = "HD"
			}
			add(i, quality, "video", match[1], thumbnailAt(thumbs, i))
		}
	}
	if len(formats) > 0 {
		return formats
	}
	imagePattern := regexp.MustCompile(`https:\/\/scontent[^"'\s<>\\]+t51\.82787[^"'\s<>\\]+\.jpg[^"'\s<>\\]*`)
	for i, match := range imagePattern.FindAllStringSubmatch(html, -1) {
		if len(match) > 0 {
			add(i, "Original", "image", match[0], match[0])
		}
	}
	return formats
}

func (e *Extractor) extractFormats(html string) []rawFormat {
	seen := map[string]bool{}
	formats := e.extractVideoFormats(html, seen)
	if len(formats) > 0 {
		return formats
	}
	return e.extractImageFormats(html, seen, "")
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
