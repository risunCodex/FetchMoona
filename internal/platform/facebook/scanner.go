package facebook

import (
	"regexp"
	"strings"
)

type fbContentType string

const (
	fbContentStory   fbContentType = "story"
	fbContentReel    fbContentType = "reel"
	fbContentVideo   fbContentType = "video"
	fbContentPost    fbContentType = "post"
	fbContentGroup   fbContentType = "group"
	fbContentUnknown fbContentType = "unknown"
)

var (
	fbVideoIDPattern = regexp.MustCompile(`/(?:reel|videos?)/(\d+)`)
	fbPostIDPatterns = []*regexp.Regexp{
		regexp.MustCompile(`/groups/[^/]+/(?:permalink|posts)/(\d+)`),
		regexp.MustCompile(`/posts/(pfbid[a-zA-Z0-9]+)`),
		regexp.MustCompile(`/posts/(\d+)`),
		regexp.MustCompile(`/permalink/(\d+)`),
		regexp.MustCompile(`story_fbid=(pfbid[a-zA-Z0-9]+)`),
		regexp.MustCompile(`story_fbid=(\d+)`),
		regexp.MustCompile(`/photos?/[^/]+/(\d+)`),
		regexp.MustCompile(`/share/p/([a-zA-Z0-9]+)`),
		regexp.MustCompile(`fbid=(\d+)`),
	}
)

func detectFBContentType(rawURL string) fbContentType {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	switch {
	case strings.Contains(lower, "/stories/"):
		return fbContentStory
	case strings.Contains(lower, "/reel/") || strings.Contains(lower, "/reels/") || strings.Contains(lower, "/share/r/"):
		return fbContentReel
	case strings.Contains(lower, "/videos/") || strings.Contains(lower, "/watch") || strings.Contains(lower, "/share/v/") || strings.Contains(lower, "/video.php"):
		return fbContentVideo
	case strings.Contains(lower, "/groups/"):
		return fbContentGroup
	case strings.Contains(lower, "/posts/") || strings.Contains(lower, "/photos/") || strings.Contains(lower, "/permalink") || strings.Contains(lower, "/share/p/") || strings.Contains(lower, "/story.php"):
		return fbContentPost
	default:
		return fbContentUnknown
	}
}

func extractFBVideoID(rawURL string) string {
	if match := fbVideoIDPattern.FindStringSubmatch(rawURL); len(match) > 1 {
		return match[1]
	}
	return ""
}

func extractFBPostID(rawURL string) string {
	for _, pattern := range fbPostIDPatterns {
		if match := pattern.FindStringSubmatch(rawURL); len(match) > 1 {
			return match[1]
		}
	}
	return ""
}

func findFBTargetBlock(htmlStr, id string, contentType fbContentType) string {
	const maxVideoSearch = 80000
	const maxPostSearch = 100000
	maxSearch := maxPostSearch
	if contentType == fbContentVideo || contentType == fbContentReel {
		maxSearch = maxVideoSearch
	}
	if strings.TrimSpace(id) == "" {
		if len(htmlStr) > maxSearch {
			return htmlStr[:maxSearch]
		}
		return htmlStr
	}
	searchKey := id
	if strings.HasPrefix(id, "pfbid") && len(id) > 30 {
		searchKey = id[5:30]
	}
	targetPos := -1
	for _, marker := range []string{`"post_id":"` + id + `"`, `"story_fbid":"` + id + `"`, `/permalink/` + id, `/posts/` + id, `"id":"` + id + `"`} {
		if pos := strings.Index(htmlStr, marker); pos >= 0 {
			targetPos = pos
			break
		}
	}
	if targetPos < 0 {
		targetPos = strings.Index(htmlStr, searchKey)
	}
	if targetPos < 0 {
		if len(htmlStr) > maxSearch {
			return htmlStr[:maxSearch]
		}
		return htmlStr
	}
	if contentType == fbContentVideo || contentType == fbContentReel {
		start := maxInt(0, targetPos-5000)
		end := minInt(len(htmlStr), targetPos+50000)
		area := htmlStr[start:end]
		for _, key := range []string{`"browser_native_hd_url":`, `"browser_native_sd_url":`, `"playable_url_quality_hd":`, `"playable_url":`, `"progressive_url":`} {
			if pos := strings.Index(area, key); pos >= 0 {
				blockStart := maxInt(0, pos-1000)
				blockEnd := minInt(len(area), pos+15000)
				return area[blockStart:blockEnd]
			}
		}
		return area
	}
	if contentType == fbContentPost || contentType == fbContentGroup || contentType == fbContentUnknown {
		if subPos := strings.Index(htmlStr[maxInt(0, targetPos-3000):], `"all_subattachments":{"count":`); subPos >= 0 {
			absolute := maxInt(0, targetPos-3000) + subPos
			end := minInt(len(htmlStr), absolute+30000)
			return htmlStr[maxInt(0, absolute-500):end]
		}
		if viewerPos := strings.Index(htmlStr[maxInt(0, targetPos-3000):], `"viewer_image":`); viewerPos >= 0 {
			absolute := maxInt(0, targetPos-3000) + viewerPos
			return htmlStr[maxInt(0, absolute-500):minInt(len(htmlStr), absolute+15000)]
		}
	}
	return htmlStr[maxInt(0, targetPos-5000):minInt(len(htmlStr), targetPos+20000)]
}

func extractFBSubattachmentsBlock(htmlStr string) string {
	start := strings.Index(htmlStr, `"all_subattachments":{"count":`)
	if start < 0 {
		return ""
	}
	nodesStart := strings.Index(htmlStr[start:], `"nodes":[`)
	if nodesStart < 0 || nodesStart > 200 {
		return ""
	}
	nodesStart += start
	depth := 0
	for i := nodesStart + len(`"nodes":`); i < len(htmlStr) && i < nodesStart+30000; i++ {
		switch htmlStr[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return htmlStr[nodesStart : i+1]
			}
		}
	}
	return ""
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
