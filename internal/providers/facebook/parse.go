package facebook

import (
	"regexp"
	"strconv"
	"strings"

	"fetchmoona/internal/downloader"
)

var (
	rePlayableHD = regexp.MustCompile(`"playable_url_quality_hd"\s*:\s*"([^"]*)"`)
	rePlayable   = regexp.MustCompile(`"playable_url"\s*:\s*"([^"]*)"`)
	reBrowserHD  = regexp.MustCompile(`"browser_native_hd_url"\s*:\s*"([^"]*)"`)
	reBrowserSD  = regexp.MustCompile(`"browser_native_sd_url"\s*:\s*"([^"]*)"`)
	reImageURI   = regexp.MustCompile(`"image"\s*:\s*\{[^}]*?"uri"\s*:\s*"([^"]*)"`)
	rePhotoImage = regexp.MustCompile(`"photo_image"\s*:\s*\{[^}]*?"uri"\s*:\s*"([^"]*)"`)
	reOgImage    = regexp.MustCompile(`<meta\s+property="og:image"\s+content="([^"]*)"`)
	reOgVideo    = regexp.MustCompile(`<meta\s+property="og:video(?::url)?"\s+content="([^"]*)"`)
	reOgTitle    = regexp.MustCompile(`<meta\s+property="og:title"\s+content="([^"]*)"`)
	reOgDesc     = regexp.MustCompile(`<meta\s+property="og:description"\s+content="([^"]*)"`)
	reOwnerName  = regexp.MustCompile(`"owner"\s*:\s*\{[^}]{0,500}?"name"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reOwnerID    = regexp.MustCompile(`"owner"\s*:\s*\{[^}]{0,500}?"id"\s*:\s*"(\d+)"`)
	reActorName  = regexp.MustCompile(`"(?:actor|page|user)"\s*:\s*\{[^}]{0,500}?"name"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	rePageName   = regexp.MustCompile(`"page_name"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reVideoID    = regexp.MustCompile(`"video_id"\s*:\s*"(\d+)"`)
	rePostID     = regexp.MustCompile(`"post_id"\s*:\s*"(\d+)"`)
	reStoryID    = regexp.MustCompile(`/(?:posts|videos|photos|reel)/(\d+)`)
	reWidth      = regexp.MustCompile(`"original_width"\s*:\s*(\d+)`)
	reHeight     = regexp.MustCompile(`"original_height"\s*:\s*(\d+)`)
	rePlayCount  = regexp.MustCompile(`"play_count"\s*:\s*(\d+)`)
	reReactCount = regexp.MustCompile(`"reaction_count"\s*:\s*\{[^}]*?"count"\s*:\s*(\d+)`)
	reCommentCnt = regexp.MustCompile(`"comment_count"\s*:\s*\{[^}]*?"total_count"\s*:\s*(\d+)`)
	reShareCount = regexp.MustCompile(`"share_count"\s*:\s*\{[^}]*?"count"\s*:\s*(\d+)`)
	// Extracts WxH from Facebook CDN stp param: stp=dst-jpg_s1080x2048 or _p843x403
	reSTPDims = regexp.MustCompile(`[_/][sp](\d+)x(\d+)`)
)

// isSticker returns true if the URL is a Facebook sticker/reaction asset.
// These use the t39.1997-6 path segment and are typically 160x160 PNGs.
func isSticker(u string) bool {
	return strings.Contains(u, "t39.1997-6")
}

// parseDimsFromURL extracts width and height from Facebook CDN stp parameter.
// Pattern: stp=dst-jpg_s1080x2048_tt6 or stp=dst-jpg_p843x403_tt6
func parseDimsFromURL(u string) (int, int) {
	if m := reSTPDims.FindStringSubmatch(u); len(m) >= 3 {
		w, _ := strconv.Atoi(m[1])
		h, _ := strconv.Atoi(m[2])
		return w, h
	}
	return 0, 0
}

// imageQualityLabel generates a quality label for a Facebook image URL.
func imageQualityLabel(u string) string {
	w, h := parseDimsFromURL(u)
	if w > 0 && h > 0 {
		return downloader.QualityLabel(w, h, false)
	}
	return "original"
}

// contentType classifies a Facebook URL based on its original (pre-redirect) form.
func contentType(originalURL string) string {
	switch {
	case strings.Contains(originalURL, "/reel/") || strings.Contains(originalURL, "/share/r/"):
		return "reel"
	case strings.Contains(originalURL, "/videos/") || strings.Contains(originalURL, "/watch") || strings.Contains(originalURL, "/share/v/"):
		return "video"
	case strings.Contains(originalURL, "/photo") || strings.Contains(originalURL, "/share/p/"):
		return "image"
	case strings.Contains(originalURL, "/stories/") || strings.Contains(originalURL, "/story"):
		return "story"
	default:
		return "post"
	}
}
