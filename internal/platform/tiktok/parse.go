package tiktok

import (
	"regexp"
	"strconv"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
)

var (
	reTitle    = regexp.MustCompile(`"title"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reNickname = regexp.MustCompile(`"nickname"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reUniqueID = regexp.MustCompile(`"unique_id"\s*:\s*"([^"]*)"`)
	rePlay     = regexp.MustCompile(`"play"\s*:\s*"([^"]*)"`)
	reWmplay   = regexp.MustCompile(`"wmplay"\s*:\s*"([^"]*)"`)
	reHdplay   = regexp.MustCompile(`"hdplay"\s*:\s*"([^"]*)"`)
	reMusic    = regexp.MustCompile(`"music"\s*:\s*"([^"]*)"`)
	reCover    = regexp.MustCompile(`"cover"\s*:\s*"([^"]*)"`)
	reDuration = regexp.MustCompile(`"duration"\s*:\s*(\d+)`)
	rePlayCnt  = regexp.MustCompile(`"play_count"\s*:\s*(\d+)`)
	reDiggCnt  = regexp.MustCompile(`"digg_count"\s*:\s*(\d+)`)
	reCmtCnt   = regexp.MustCompile(`"comment_count"\s*:\s*(\d+)`)
	reShareCnt = regexp.MustCompile(`"share_count"\s*:\s*(\d+)`)
	reImages   = regexp.MustCompile(`"images"\s*:\s*\[([^\]]*)\]`)
	reImageURL = regexp.MustCompile(`"([^"]+)"`)
	reVideoID  = regexp.MustCompile(`"id"\s*:\s*"(\d{7,25})"`)
)

// parseTikwm parses a tikwm.com API response into an extract.Result.
func parseTikwm(body string) (*extract.Result, error) {
	result := &extract.Result{Platform: "tiktok", Media: []extract.MediaItem{}}

	if m := reTitle.FindStringSubmatch(body); len(m) >= 2 {
		result.Title = media.UnescapeJSON(m[1])
	}
	if m := reNickname.FindStringSubmatch(body); len(m) >= 2 {
		result.Author = media.UnescapeJSON(m[1])
	}
	if m := reUniqueID.FindStringSubmatch(body); len(m) >= 2 {
		result.AuthorID = m[1]
	}
	if m := reVideoID.FindStringSubmatch(body); len(m) >= 2 {
		result.PostID = m[1]
	}
	if m := reCover.FindStringSubmatch(body); len(m) >= 2 {
		result.Thumbnail = media.UnescapeJSON(m[1])
	}
	if m := reDuration.FindStringSubmatch(body); len(m) >= 2 {
		if d, err := strconv.ParseFloat(m[1], 64); err == nil {
			result.Duration = d
		}
	}

	// Slideshow detection
	if im := reImages.FindStringSubmatch(body); len(im) >= 2 && strings.TrimSpace(im[1]) != "" {
		result.ContentType = "carousel"
		for _, u := range reImageURL.FindAllStringSubmatch(im[1], -1) {
			imgURL := media.UnescapeJSON(u[1])
			if !isHTTPURL(imgURL) {
				continue
			}
			result.Media = append(result.Media, extract.MediaItem{
				Quality: "original",
				URL:     imgURL,
				Ext:     "jpg",
			})
		}
	} else {
		result.ContentType = "video"
		if m := reHdplay.FindStringSubmatch(body); len(m) >= 2 && m[1] != "" {
			if u := media.UnescapeJSON(m[1]); isHTTPURL(u) {
				result.Media = append(result.Media, extract.MediaItem{Quality: "hd", URL: u, Ext: "mp4"})
			}
		}
		if m := rePlay.FindStringSubmatch(body); len(m) >= 2 && m[1] != "" {
			if u := media.UnescapeJSON(m[1]); isHTTPURL(u) {
				result.Media = append(result.Media, extract.MediaItem{Quality: "sd", URL: u, Ext: "mp4"})
			}
		}
		if m := reWmplay.FindStringSubmatch(body); len(m) >= 2 && m[1] != "" {
			if u := media.UnescapeJSON(m[1]); isHTTPURL(u) {
				result.Media = append(result.Media, extract.MediaItem{Quality: "watermark", URL: u, Ext: "mp4"})
			}
		}
		if m := reMusic.FindStringSubmatch(body); len(m) >= 2 && m[1] != "" {
			if u := media.UnescapeJSON(m[1]); isHTTPURL(u) {
				result.Media = append(result.Media, extract.MediaItem{Quality: "audio", URL: u, Ext: "mp3"})
			}
		}
	}

	parseStats(body, result)

	if len(result.Media) == 0 {
		return nil, extract.NoMedia()
	}
	return result, nil
}

func parseStats(body string, result *extract.Result) {
	result.Engagement.Views = extract.ParseRegexInt64(rePlayCnt, body)
	result.Engagement.Likes = extract.ParseRegexInt64(reDiggCnt, body)
	result.Engagement.Comments = extract.ParseRegexInt64(reCmtCnt, body)
	result.Engagement.Shares = extract.ParseRegexInt64(reShareCnt, body)
}

// isHTTPURL validates that a URL uses http/https scheme.
// Full SSRF validation happens at the download layer (api/download.go).
func isHTTPURL(u string) bool {
	lower := strings.ToLower(u)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}
