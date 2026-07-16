package twitter

import (
	"regexp"
	"sort"
	"strconv"

	"fetchmoona/internal/downloader"
)

var (
	reFullText    = regexp.MustCompile(`"full_text"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reLegacyText  = regexp.MustCompile(`"text"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reScreenName  = regexp.MustCompile(`"screen_name"\s*:\s*"([^"]*)"`)
	reUserName    = regexp.MustCompile(`"name"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reVariants    = regexp.MustCompile(`(?s)"variants"\s*:\s*\[(.*?)\]`)
	reVariant     = regexp.MustCompile(`(?s)\{[^{}]*?"bitrate"\s*:\s*(\d+)[^{}]*?"url"\s*:\s*"([^"]*)"[^{}]*?\}`)
	reVariantURL  = regexp.MustCompile(`"url"\s*:\s*"([^"]*\.m3u8[^"]*)"`)
	rePhotoMedia  = regexp.MustCompile(`"media_url_https"\s*:\s*"([^"]*)"`)
	reViewCount   = regexp.MustCompile(`"views"\s*:\s*\{[^}]*?"count"\s*:\s*"(\d+)"`)
	reFavCount    = regexp.MustCompile(`"favorite_count"\s*:\s*(\d+)`)
	reRetweet     = regexp.MustCompile(`"retweet_count"\s*:\s*(\d+)`)
	reReply       = regexp.MustCompile(`"reply_count"\s*:\s*(\d+)`)
	reDuration    = regexp.MustCompile(`"duration_millis"\s*:\s*(\d+)`)
	reVidDims     = regexp.MustCompile(`/vid/(?:avc1/)?(\d+)x(\d+)/`)
	reAuthorRestI = regexp.MustCompile(`(?s)"user_results".*?"rest_id"\s*:\s*"(\d+)"`)
)

// parseGraphQL extracts media from a Twitter GraphQL JSON response.
func parseGraphQL(body string) (*downloader.Result, error) {
	result := &downloader.Result{Platform: "twitter", Media: []downloader.MediaItem{}}

	// Text/title
	if m := reFullText.FindStringSubmatch(body); len(m) >= 2 {
		result.Title = downloader.UnescapeJSON(m[1])
	} else if m := reLegacyText.FindStringSubmatch(body); len(m) >= 2 {
		result.Title = downloader.UnescapeJSON(m[1])
	}

	// Author
	if m := reScreenName.FindStringSubmatch(body); len(m) >= 2 {
		result.Author = m[1]
	}
	if m := reAuthorRestI.FindStringSubmatch(body); len(m) >= 2 {
		result.AuthorID = m[1]
	}

	// Video variants
	videoItems := parseVideoVariants(body)
	if len(videoItems) > 0 {
		result.ContentType = "video"
		result.Media = videoItems
		if m := reDuration.FindStringSubmatch(body); len(m) >= 2 {
			if ms, err := strconv.ParseFloat(m[1], 64); err == nil {
				result.Duration = ms / 1000.0
			}
		}
	} else {
		// Photos
		photos := downloader.Dedupe(rePhotoMedia.FindAllStringSubmatch(body, -1))
		for _, p := range photos {
			u := downloader.UnescapeJSON(p)
			result.Media = append(result.Media, downloader.MediaItem{
				Quality: "original",
				URL:     u + "?name=orig",
				Ext:     downloader.ExtOrDefault(u, "jpg"),
			})
		}
		if len(result.Media) > 0 {
			result.ContentType = "image"
		}
	}

	// Thumbnail
	if len(result.Media) > 0 && result.ContentType == "video" {
		if m := rePhotoMedia.FindStringSubmatch(body); len(m) >= 2 {
			result.Thumbnail = downloader.UnescapeJSON(m[1])
		}
	}

	parseEngagement(body, result)

	if len(result.Media) == 0 {
		return nil, downloader.NoMedia()
	}
	return result, nil
}

// parseVideoVariants extracts MP4 video variants sorted by quality descending.
func parseVideoVariants(body string) []downloader.MediaItem {
	vm := reVariants.FindStringSubmatch(body)
	if len(vm) < 2 {
		return nil
	}
	block := vm[1]

	type variant struct {
		bitrate int
		url     string
	}
	var variants []variant
	for _, m := range reVariant.FindAllStringSubmatch(block, -1) {
		bitrate, _ := strconv.Atoi(m[1])
		variants = append(variants, variant{bitrate: bitrate, url: downloader.UnescapeJSON(m[2])})
	}

	sort.Slice(variants, func(i, j int) bool {
		return variants[i].bitrate > variants[j].bitrate
	})

	var items []downloader.MediaItem
	for _, v := range variants {
		item := downloader.MediaItem{
			URL: v.url,
			Ext: "mp4",
		}
		if dims := reVidDims.FindStringSubmatch(v.url); len(dims) >= 3 {
			item.Width, _ = strconv.Atoi(dims[1])
			item.Height, _ = strconv.Atoi(dims[2])
			item.Quality = dims[2] + "p"
		} else {
			item.Quality = strconv.Itoa(v.bitrate/1000) + "k"
		}
		items = append(items, item)
	}
	return items
}

// parseEngagement fills the engagement stats from the response body.
func parseEngagement(body string, result *downloader.Result) {
	result.Engagement.Views = downloader.ParseRegexInt64(reViewCount, body)
	result.Engagement.Likes = downloader.ParseRegexInt64(reFavCount, body)
	result.Engagement.Comments = downloader.ParseRegexInt64(reReply, body)
	result.Engagement.Shares = downloader.ParseRegexInt64(reRetweet, body)
}
