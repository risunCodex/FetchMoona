package twitter

import (
	"regexp"
	"strconv"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
)

var (
	reFxText    = regexp.MustCompile(`"text"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reFxName    = regexp.MustCompile(`"name"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reFxScreen  = regexp.MustCompile(`"screen_name"\s*:\s*"([^"]*)"`)
	reFxVideo   = regexp.MustCompile(`"url"\s*:\s*"(https:\\?/\\?/video\.twimg\.com[^"]*)"`)
	reFxPhoto   = regexp.MustCompile(`"url"\s*:\s*"(https:\\?/\\?/pbs\.twimg\.com\\?/media\\?/[^"]*)"`)
	reFxLikes   = regexp.MustCompile(`"likes"\s*:\s*(\d+)`)
	reFxRTs     = regexp.MustCompile(`"retweets"\s*:\s*(\d+)`)
	reFxReplies = regexp.MustCompile(`"replies"\s*:\s*(\d+)`)
	reFxViews   = regexp.MustCompile(`"views"\s*:\s*(\d+)`)
	reFxAuthID  = regexp.MustCompile(`(?s)"author"\s*:\s*\{[^}]*?"id"\s*:\s*"(\d+)"`)
)

// parseFxTwitter extracts media from an FxTwitter API JSON response.
func parseFxTwitter(body string) (*extract.Result, error) {
	result := &extract.Result{Platform: "twitter", Media: []extract.MediaItem{}}

	if m := reFxText.FindStringSubmatch(body); len(m) >= 2 {
		result.Title = media.UnescapeJSON(m[1])
	}
	if m := reFxName.FindStringSubmatch(body); len(m) >= 2 {
		result.Author = media.UnescapeJSON(m[1])
	}
	if m := reFxScreen.FindStringSubmatch(body); len(m) >= 2 && result.Author == "" {
		result.Author = m[1]
	}
	if m := reFxAuthID.FindStringSubmatch(body); len(m) >= 2 {
		result.AuthorID = m[1]
	}

	// Videos take priority
	videos := media.Dedupe(reFxVideo.FindAllStringSubmatch(body, -1))
	for _, v := range videos {
		u := media.UnescapeJSON(v)
		item := extract.MediaItem{URL: u, Ext: "mp4"}
		if dims := reVidDims.FindStringSubmatch(u); len(dims) >= 3 {
			item.Width, _ = strconv.Atoi(dims[1])
			item.Height, _ = strconv.Atoi(dims[2])
			item.Quality = media.QualityLabel(item.Width, item.Height, true)
		} else {
			item.Quality = media.QualityFromURL(u)
			if item.Quality == "" {
				item.Quality = "best"
			}
		}
		result.Media = append(result.Media, item)
	}
	if len(result.Media) > 0 {
		result.ContentType = "video"
		// Set thumbnail from first photo URL if available
		if photos := media.Dedupe(reFxPhoto.FindAllStringSubmatch(body, -1)); len(photos) > 0 {
			result.Thumbnail = media.UnescapeJSON(photos[0])
		}
	} else {
		photos := media.Dedupe(reFxPhoto.FindAllStringSubmatch(body, -1))
		for _, p := range photos {
			u := media.UnescapeJSON(p)
			result.Media = append(result.Media, extract.MediaItem{
				Quality: "original",
				URL:     u,
				Ext:     media.ExtOrDefault(u, "jpg"),
			})
		}
		if len(result.Media) > 0 {
			result.ContentType = "image"
		}
	}

	if m := reFxViews.FindStringSubmatch(body); len(m) >= 2 {
		if v, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			result.Engagement.Views = extract.Int64Ptr(v)
		}
	}
	result.Engagement.Likes = extract.ParseRegexInt64(reFxLikes, body)
	result.Engagement.Comments = extract.ParseRegexInt64(reFxReplies, body)
	result.Engagement.Shares = extract.ParseRegexInt64(reFxRTs, body)

	if len(result.Media) == 0 {
		return nil, extract.NoMedia()
	}
	return result, nil
}
