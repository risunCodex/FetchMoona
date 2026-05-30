package threads

import (
	"html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
)

var (
	metaPropertyRegex  = regexp.MustCompile(`(?is)<meta[^>]+property=["']([^"']+)["'][^>]+content=["']([^"']*)["'][^>]*>`)
	metaContentRegex   = regexp.MustCompile(`(?is)<meta[^>]+content=["']([^"']*)["'][^>]+property=["']([^"']+)["'][^>]*>`)
	mediaURLRegex      = regexp.MustCompile(`https:(?:\\/\\/|//)[^"'\s<>]{1,1000}(?:\.mp4|\.m3u8|\.jpg|\.jpeg|\.png|\.webp)(?:\?[^"'\s<>]*)?`)
	likesCountRegex    = regexp.MustCompile(`(?is)aria-label=["'](?:Suka|Like|Gefällt|J'aime|いいね|좋아요|Me gusta|Curtir|Нравится)["'][^>]*>.*?<span[^>]*>([0-9][0-9.,KMBkmb]*)</span>`)
	commentsCountRegex = regexp.MustCompile(`(?is)aria-label=["'](?:Komentar|Comment|Kommentar|Commentaire|コメント|댓글|Comentario|Comentar|Комментарии)["'][^>]*>.*?<span[^>]*>([0-9][0-9.,KMBkmb]*)</span>`)
	sharesCountRegex   = regexp.MustCompile(`(?is)aria-label=["'](?:Bagikan|Share|Kirim ulang|Repost|Teilen|Partager|シェア|공유|Compartir|Compartilhar|Поделиться)["'][^>]*>.*?<span[^>]*>([0-9][0-9.,KMBkmb]*)</span>`)
	jsonNumberRegex    = regexp.MustCompile(`(?is)"([a-z_]+)"\s*:\s*(\d+)`)
	postIDRegex        = regexp.MustCompile(`/@[^/]+/post/([A-Za-z0-9_-]+)`)
	authorRegex        = regexp.MustCompile(`/@([^/]+)/post/[A-Za-z0-9_-]+`)
)

type mediaCandidate struct {
	url   string
	score int
}

// parseMetaProperties extracts og: meta tags from HTML.
func parseMetaProperties(body string) map[string]string {
	out := map[string]string{}
	for _, m := range metaPropertyRegex.FindAllStringSubmatch(body, -1) {
		if len(m) >= 3 {
			out[strings.ToLower(strings.TrimSpace(m[1]))] = strings.TrimSpace(html.UnescapeString(m[2]))
		}
	}
	for _, m := range metaContentRegex.FindAllStringSubmatch(body, -1) {
		if len(m) >= 3 {
			key := strings.ToLower(strings.TrimSpace(m[2]))
			if _, ok := out[key]; !ok {
				out[key] = strings.TrimSpace(html.UnescapeString(m[1]))
			}
		}
	}
	return out
}

// collectMediaURLs scans the full body for media URLs, scores them, and returns
// deduplicated videos and images sorted by quality score.
func collectMediaURLs(body string, meta map[string]string) ([]string, []string) {
	videos := map[string]mediaCandidate{}
	images := map[string]mediaCandidate{}

	for _, m := range mediaURLRegex.FindAllString(body, -1) {
		u := normalizeMediaURL(m)
		if !isCandidateMedia(u) {
			continue
		}
		lower := strings.ToLower(u)
		switch {
		case strings.Contains(lower, ".mp4") || strings.Contains(lower, ".m3u8"):
			upsert(videos, mediaKey(u), u, scoreVideo(u))
		case strings.Contains(lower, ".jpg") || strings.Contains(lower, ".jpeg") || strings.Contains(lower, ".png") || strings.Contains(lower, ".webp"):
			upsert(images, mediaKey(u), u, scoreImage(u))
		}
	}

	// Boost og: meta URLs
	if v := normalizeMediaURL(meta["og:video"]); v != "" {
		upsert(videos, mediaKey(v), v, scoreVideo(v)+250)
	}
	if i := normalizeMediaURL(meta["og:image"]); i != "" && isCandidateMedia(i) {
		upsert(images, mediaKey(i), i, scoreImage(i)+100)
	}

	videoList := sortedByScore(videos)
	imageList := sortedByScore(images)

	// If videos found, return only videos (images are thumbnails)
	if len(videoList) > 0 {
		return videoList, nil
	}
	return nil, imageList
}

// parseEngagement extracts likes, comments, shares, views from HTML.
func parseEngagement(body string) (likes, comments, shares, views int64) {
	likes = parseMetric(body, likesCountRegex)
	comments = parseMetric(body, commentsCountRegex)
	shares = parseMetric(body, sharesCountRegex)

	for _, m := range jsonNumberRegex.FindAllStringSubmatch(body, -1) {
		if len(m) < 3 {
			continue
		}
		key := strings.ToLower(m[1])
		n, _ := strconv.ParseInt(m[2], 10, 64)
		switch key {
		case "play_count", "view_count":
			if n > views {
				views = n
			}
		case "like_count":
			if n > likes {
				likes = n
			}
		case "comment_count":
			if n > comments {
				comments = n
			}
		case "reshare_count", "share_count":
			if n > shares {
				shares = n
			}
		}
	}
	return
}

// buildResult constructs the final extract.Result from parsed data.
func buildResult(rawURL string, meta map[string]string, videos, images []string, likes, comments, shares, views int64, resolvedURL string) *extract.Result {
	result := &extract.Result{
		Platform: "threads",
		Media:    []extract.MediaItem{},
	}

	// Title & author
	result.Title = strings.TrimSpace(meta["og:title"])
	if result.Title == "" {
		result.Title = strings.TrimSpace(meta["og:description"])
	}
	if m := authorRegex.FindStringSubmatch(resolvedURL); len(m) >= 2 {
		result.Author = m[1]
	}
	if m := postIDRegex.FindStringSubmatch(resolvedURL); len(m) >= 2 {
		result.PostID = m[1]
	}

	// Thumbnail
	if img := normalizeMediaURL(meta["og:image"]); img != "" && isCandidateMedia(img) {
		result.Thumbnail = img
	} else if len(images) > 0 {
		result.Thumbnail = images[0]
	}

	// Media items
	for _, v := range videos {
		result.Media = append(result.Media, extract.MediaItem{
			Quality: videoQuality(v),
			URL:     v,
			Ext:     media.ExtOrDefault(v, "mp4"),
		})
	}
	for _, img := range images {
		result.Media = append(result.Media, extract.MediaItem{
			Quality: "original",
			URL:     img,
			Ext:     media.ExtOrDefault(img, "jpg"),
		})
	}

	// Content type
	switch {
	case len(videos) > 0:
		result.ContentType = "video"
	case len(result.Media) > 1:
		result.ContentType = "carousel"
	case len(result.Media) == 1:
		result.ContentType = "image"
	default:
		result.ContentType = "post"
	}

	// Engagement
	if views > 0 {
		result.Engagement.Views = extract.Int64Ptr(views)
	}
	if likes > 0 {
		result.Engagement.Likes = extract.Int64Ptr(likes)
	}
	if comments > 0 {
		result.Engagement.Comments = extract.Int64Ptr(comments)
	}
	if shares > 0 {
		result.Engagement.Shares = extract.Int64Ptr(shares)
	}

	return result
}

// --- helpers ---

func normalizeMediaURL(value string) string {
	v := strings.TrimSpace(value)
	v = strings.Trim(v, `"'`)
	v = strings.ReplaceAll(v, `\/`, `/`)
	v = strings.ReplaceAll(v, `\u0026`, `&`)
	v = strings.ReplaceAll(v, `\u0025`, `%`)
	v = html.UnescapeString(v)
	if strings.HasPrefix(v, "//") {
		v = "https:" + v
	}
	if !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
		return ""
	}
	return v
}

func isCandidateMedia(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	lower := strings.ToLower(raw)
	// Filter noise
	if strings.Contains(lower, "static.cdninstagram.com") ||
		strings.Contains(lower, "/rsrc.php") ||
		strings.Contains(lower, "profile_pic") {
		return false
	}
	path := strings.ToLower(u.Path)
	return strings.HasSuffix(path, ".mp4") || strings.HasSuffix(path, ".m3u8") ||
		strings.HasSuffix(path, ".jpg") || strings.HasSuffix(path, ".jpeg") ||
		strings.HasSuffix(path, ".png") || strings.HasSuffix(path, ".webp")
}

func mediaKey(urlStr string) string {
	u, err := url.Parse(urlStr)
	if err != nil {
		return urlStr
	}
	if ig := u.Query().Get("ig_cache_key"); ig != "" {
		return strings.ToLower(u.Host+u.Path) + "|" + ig
	}
	return strings.ToLower(u.Host + u.Path)
}

func scoreVideo(urlStr string) int {
	score := 1000
	lower := strings.ToLower(urlStr)
	if strings.Contains(lower, "xpv_progressive") {
		score += 400
	}
	for _, tok := range []string{"1280", "1080", "720", "480"} {
		if strings.Contains(lower, tok) {
			n, _ := strconv.Atoi(tok)
			score += n / 4
			break
		}
	}
	if strings.Contains(lower, "dash") {
		score -= 100
	}
	return score
}

func scoreImage(urlStr string) int {
	score := 100
	lower := strings.ToLower(urlStr)
	if strings.Contains(lower, "profile_pic") {
		return -10000
	}
	if strings.Contains(lower, "ig_cache_key=") {
		score += 700
	}
	return score
}

func upsert(store map[string]mediaCandidate, key, urlStr string, score int) {
	if key == "" || urlStr == "" {
		return
	}
	if existing, ok := store[key]; !ok || score > existing.score {
		store[key] = mediaCandidate{url: urlStr, score: score}
	}
}

func sortedByScore(set map[string]mediaCandidate) []string {
	arr := make([]mediaCandidate, 0, len(set))
	for _, v := range set {
		arr = append(arr, v)
	}
	sort.SliceStable(arr, func(i, j int) bool {
		if arr[i].score == arr[j].score {
			return arr[i].url < arr[j].url
		}
		return arr[i].score > arr[j].score
	})
	out := make([]string, 0, len(arr))
	for _, c := range arr {
		out = append(out, c.url)
	}
	return out
}

func parseMetric(body string, re *regexp.Regexp) int64 {
	m := re.FindStringSubmatch(body)
	if len(m) < 2 {
		return 0
	}
	return parseHumanInt(m[1])
}

var reThousandsSep = regexp.MustCompile(`(\d)\.(\d{3})(?:\b|[KMBkmb])`)

func parseHumanInt(s string) int64 {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, ",", "")
	// Only remove dots that are thousands separators (digit.3digits boundary),
	// preserving decimal points before multiplier suffixes like "1.5K".
	for reThousandsSep.MatchString(s) {
		s = reThousandsSep.ReplaceAllString(s, "${1}${2}")
	}
	lower := strings.ToLower(s)
	multiplier := int64(1)
	if strings.HasSuffix(lower, "k") {
		multiplier = 1000
		lower = lower[:len(lower)-1]
	} else if strings.HasSuffix(lower, "m") {
		multiplier = 1000000
		lower = lower[:len(lower)-1]
	} else if strings.HasSuffix(lower, "b") {
		multiplier = 1000000000
		lower = lower[:len(lower)-1]
	}
	// Handle decimal values like "1.5" (after removing thousands separators).
	if strings.Contains(lower, ".") {
		f, _ := strconv.ParseFloat(lower, 64)
		return int64(f * float64(multiplier))
	}
	n, _ := strconv.ParseInt(lower, 10, 64)
	return n * multiplier
}

func videoQuality(urlStr string) string {
	if q := media.QualityFromURL(urlStr); q != "" {
		return q
	}
	lower := strings.ToLower(urlStr)
	if strings.Contains(lower, ".m3u8") {
		return "hls"
	}
	return "hd"
}
