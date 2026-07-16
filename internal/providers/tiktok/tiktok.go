package tiktok

import (
	"context"
	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const tikwmAPI = "https://www.tikwm.com/api/"

// Extractor extracts media from TikTok videos and slideshows.
type Extractor struct {
	client *browser.Client
}

// NewExtractor creates a TikTok extractor. The cookie pool is unused (public API).
func NewExtractor(client *browser.Client, _ *browser.Pool) *Extractor {
	return &Extractor{client: client}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "tiktok" }

// CanHandle reports whether the URL is a TikTok URL.
func (e *Extractor) CanHandle(rawURL string) bool {
	return strings.Contains(rawURL, "tiktok.com")
}

// Extract fetches media metadata via the tikwm.com API.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*downloader.Result, error) {
	form := url.Values{}
	form.Set("url", rawURL)
	form.Set("hd", "1")

	body, err := e.client.Post(tikwmAPI).
		ContentType("application/x-www-form-urlencoded").
		Body(strings.NewReader(form.Encode())).
		FetchJSON(ctx)
	if err != nil {
		return nil, downloader.Upstream("tikwm request failed", err)
	}

	return parseTikwm(body)
}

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

// parseTikwm parses a tikwm.com API response into an downloader.Result.
func parseTikwm(body string) (*downloader.Result, error) {
	result := &downloader.Result{Platform: "tiktok", Media: []downloader.MediaItem{}}

	if m := reTitle.FindStringSubmatch(body); len(m) >= 2 {
		result.Title = downloader.UnescapeJSON(m[1])
	}
	if m := reNickname.FindStringSubmatch(body); len(m) >= 2 {
		result.Author = downloader.UnescapeJSON(m[1])
	}
	if m := reUniqueID.FindStringSubmatch(body); len(m) >= 2 {
		result.AuthorID = m[1]
	}
	if m := reVideoID.FindStringSubmatch(body); len(m) >= 2 {
		result.PostID = m[1]
	}
	if m := reCover.FindStringSubmatch(body); len(m) >= 2 {
		result.Thumbnail = downloader.UnescapeJSON(m[1])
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
			imgURL := downloader.UnescapeJSON(u[1])
			if !isHTTPURL(imgURL) {
				continue
			}
			result.Media = append(result.Media, downloader.MediaItem{
				Quality: "original",
				URL:     imgURL,
				Ext:     "jpg",
			})
		}
	} else {
		result.ContentType = "video"
		if m := reHdplay.FindStringSubmatch(body); len(m) >= 2 && m[1] != "" {
			if u := downloader.UnescapeJSON(m[1]); isHTTPURL(u) {
				result.Media = append(result.Media, downloader.MediaItem{Quality: "hd", URL: u, Ext: "mp4"})
			}
		}
		if m := rePlay.FindStringSubmatch(body); len(m) >= 2 && m[1] != "" {
			if u := downloader.UnescapeJSON(m[1]); isHTTPURL(u) {
				result.Media = append(result.Media, downloader.MediaItem{Quality: "sd", URL: u, Ext: "mp4"})
			}
		}
		if m := reWmplay.FindStringSubmatch(body); len(m) >= 2 && m[1] != "" {
			if u := downloader.UnescapeJSON(m[1]); isHTTPURL(u) {
				result.Media = append(result.Media, downloader.MediaItem{Quality: "watermark", URL: u, Ext: "mp4"})
			}
		}
		if m := reMusic.FindStringSubmatch(body); len(m) >= 2 && m[1] != "" {
			if u := downloader.UnescapeJSON(m[1]); isHTTPURL(u) {
				result.Media = append(result.Media, downloader.MediaItem{Quality: "audio", URL: u, Ext: "mp3"})
			}
		}
	}

	parseStats(body, result)

	if len(result.Media) == 0 {
		return nil, downloader.NoMedia()
	}
	return result, nil
}

func parseStats(body string, result *downloader.Result) {
	result.Engagement.Views = downloader.ParseRegexInt64(rePlayCnt, body)
	result.Engagement.Likes = downloader.ParseRegexInt64(reDiggCnt, body)
	result.Engagement.Comments = downloader.ParseRegexInt64(reCmtCnt, body)
	result.Engagement.Shares = downloader.ParseRegexInt64(reShareCnt, body)
}

// isHTTPURL validates that a URL uses http/https scheme.
// Full SSRF validation happens at the download layer (api/download.go).
func isHTTPURL(u string) bool {
	lower := strings.ToLower(u)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}
