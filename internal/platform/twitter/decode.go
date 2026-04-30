package twitter

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"fetchmoona/internal/extract"
)

var variantDimensionPattern = regexp.MustCompile(`/(\d{2,5})x(\d{2,5})/`)

type twitterSize struct {
	H      int    `json:"h"`
	W      int    `json:"w"`
	Resize string `json:"resize"`
}

func decodeSyndication(reader io.Reader, statusID string) (*tweetData, error) {
	var payload struct {
		Typename          string `json:"__typename"`
		Text              string `json:"text"`
		FullText          string `json:"full_text"`
		FavoriteCount     int64  `json:"favorite_count"`
		RetweetCount      int64  `json:"retweet_count"`
		ReplyCount        int64  `json:"reply_count"`
		ConversationCount int64  `json:"conversation_count"`
		User              struct {
			Name       string `json:"name"`
			ScreenName string `json:"screen_name"`
		} `json:"user"`
		MediaDetails []struct {
			Type          string `json:"type"`
			MediaURLHTTPS string `json:"media_url_https"`
			OriginalInfo  struct {
				Height int `json:"height"`
				Width  int `json:"width"`
			} `json:"original_info"`
			Sizes struct {
				Large  twitterSize `json:"large"`
				Medium twitterSize `json:"medium"`
				Small  twitterSize `json:"small"`
				Thumb  twitterSize `json:"thumb"`
			} `json:"sizes"`
			VideoInfo struct {
				Variants []struct {
					Bitrate int    `json:"bitrate"`
					URL     string `json:"url"`
				} `json:"variants"`
			} `json:"video_info"`
		} `json:"media_details"`
		MediaDetailsCamel []struct {
			Type          string `json:"type"`
			MediaURLHTTPS string `json:"media_url_https"`
			OriginalInfo  struct {
				Height int `json:"height"`
				Width  int `json:"width"`
			} `json:"original_info"`
			Sizes struct {
				Large  twitterSize `json:"large"`
				Medium twitterSize `json:"medium"`
				Small  twitterSize `json:"small"`
				Thumb  twitterSize `json:"thumb"`
			} `json:"sizes"`
			VideoInfo struct {
				Variants []struct {
					Bitrate int    `json:"bitrate"`
					URL     string `json:"url"`
				} `json:"variants"`
			} `json:"video_info"`
		} `json:"mediaDetails"`
	}
	if err := json.NewDecoder(reader).Decode(&payload); err != nil {
		return nil, extract.Wrap(extract.KindExtractionFailed, "invalid twitter payload", err)
	}
	if strings.EqualFold(strings.TrimSpace(payload.Typename), "TweetTombstone") {
		return nil, extract.Wrap(extract.KindExtractionFailed, "no media found in tweet", nil)
	}
	mediaSource := payload.MediaDetails
	if len(mediaSource) == 0 && len(payload.MediaDetailsCamel) > 0 {
		mediaSource = make([]struct {
			Type          string `json:"type"`
			MediaURLHTTPS string `json:"media_url_https"`
			OriginalInfo  struct {
				Height int `json:"height"`
				Width  int `json:"width"`
			} `json:"original_info"`
			Sizes struct {
				Large  twitterSize `json:"large"`
				Medium twitterSize `json:"medium"`
				Small  twitterSize `json:"small"`
				Thumb  twitterSize `json:"thumb"`
			} `json:"sizes"`
			VideoInfo struct {
				Variants []struct {
					Bitrate int    `json:"bitrate"`
					URL     string `json:"url"`
				} `json:"variants"`
			} `json:"video_info"`
		}, len(payload.MediaDetailsCamel))
		copy(mediaSource, payload.MediaDetailsCamel)
	}
	items := make([]extract.MediaItem, 0, len(mediaSource))
	for _, item := range mediaSource {
		mediaType := strings.ToLower(strings.TrimSpace(item.Type))
		switch mediaType {
		case "photo":
			url := strings.TrimSpace(item.MediaURLHTTPS)
			if url == "" {
				continue
			}
			sources := photoSources(url, item.OriginalInfo.Width, item.OriginalInfo.Height, item.Sizes)
			items = append(items, extract.MediaItem{Index: len(items), Type: "image", ThumbnailURL: url, Sources: sources})
		case "video", "animated_gif":
			sources := make([]extract.MediaSource, 0, len(item.VideoInfo.Variants))
			seen := map[string]struct{}{}
			for _, variant := range item.VideoInfo.Variants {
				variantURL := strings.TrimSpace(variant.URL)
				if variantURL == "" {
					continue
				}
				if _, ok := seen[variantURL]; ok {
					continue
				}
				seen[variantURL] = struct{}{}
				width, height := dimensionsFromVariantURL(variantURL)
				sources = append(sources, extract.MediaSource{Quality: qualityFromVariant(variantURL, variant.Bitrate), URL: variantURL, MIMEType: mimeTypeFromVariantURL(variantURL), Container: containerFromVariantURL(variantURL), Width: width, Height: height, HasVideo: true, HasAudio: strings.Contains(strings.ToLower(variantURL), ".mp4"), IsProgressive: strings.Contains(strings.ToLower(variantURL), ".mp4")})
			}
			sources = filterSources(sources)
			if len(sources) == 0 {
				continue
			}
			sort.Slice(sources, func(i, j int) bool { return twitterSourceLess(sources[i], sources[j]) })
			items = append(items, extract.MediaItem{Index: len(items), Type: "video", ThumbnailURL: strings.TrimSpace(item.MediaURLHTTPS), Sources: sources})
		}
	}
	if len(items) == 0 {
		return nil, extract.Wrap(extract.KindExtractionFailed, "no media found in tweet", nil)
	}
	comments := payload.ReplyCount
	if payload.ConversationCount > comments {
		comments = payload.ConversationCount
	}
	return &tweetData{ID: statusID, Text: extract.FirstNonEmpty(strings.TrimSpace(payload.FullText), strings.TrimSpace(payload.Text)), AuthorName: strings.TrimSpace(payload.User.Name), AuthorHandle: strings.TrimSpace(payload.User.ScreenName), Engagement: extract.Engagement{Likes: extract.SanitizeStat(payload.FavoriteCount), Comments: extract.SanitizeStat(comments), Shares: extract.SanitizeStat(payload.RetweetCount)}, Media: items}, nil
}

func qualityFromVariant(rawURL string, bitrate int) string {
	if width, height := dimensionsFromVariantURL(rawURL); width > 0 && height > 0 {
		return formatDimensionLabel(width, height)
	}
	if quality := qualityFromVariantURL(rawURL); quality != "" {
		return quality
	}
	return qualityFromBitrate(bitrate)
}

func qualityFromVariantURL(rawURL string) string {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	for _, token := range []string{"2160p", "1440p", "1080p", "720p", "480p", "360p", "240p", "144p"} {
		if strings.Contains(lower, token) {
			return token
		}
	}
	for _, token := range []string{"/4k", "/2k", "/fhd", "/hd", "/sd"} {
		if strings.Contains(lower, token) {
			switch token {
			case "/4k":
				return "2160p"
			case "/2k":
				return "1440p"
			case "/fhd":
				return "1080p"
			case "/hd":
				return "720p"
			case "/sd":
				return "480p"
			}
		}
	}
	return ""
}

func qualityFromBitrate(bitrate int) string {
	if bitrate <= 0 {
		return "default"
	}
	bitrateMbps := float64(bitrate) / 1_000_000
	switch {
	case bitrateMbps >= 8:
		return "1440p"
	case bitrateMbps >= 5:
		return "1080p"
	case bitrateMbps >= 2.5:
		return "720p"
	case bitrateMbps >= 1.2:
		return "480p"
	default:
		return "360p"
	}
}

func dimensionsFromVariantURL(rawURL string) (int, int) {
	matches := variantDimensionPattern.FindStringSubmatch(strings.TrimSpace(rawURL))
	if len(matches) != 3 {
		return 0, 0
	}
	var width, height int
	if _, err := fmt.Sscanf(matches[1], "%d", &width); err != nil {
		return 0, 0
	}
	if _, err := fmt.Sscanf(matches[2], "%d", &height); err != nil {
		return 0, 0
	}
	return width, height
}

func formatDimensionLabel(width, height int) string {
	base := fmt.Sprintf("%dx%d", width, height)
	switch {
	case height >= 2160:
		return base + " (4K)"
	case height >= 1440:
		return base + " (2K)"
	case height >= 1080:
		return base + " (FHD)"
	case height >= 720:
		return base + " (HD)"
	case height >= 480:
		return base + " (SD)"
	default:
		return base
	}
}

func photoSources(originalURL string, originalWidth, originalHeight int, sizes struct {
	Large  twitterSize `json:"large"`
	Medium twitterSize `json:"medium"`
	Small  twitterSize `json:"small"`
	Thumb  twitterSize `json:"thumb"`
}) []extract.MediaSource {
	url := strings.TrimSpace(originalURL)
	if url == "" {
		return nil
	}
	sources := make([]extract.MediaSource, 0, 4)
	appendSource := func(label, suffix string, width, height int) {
		variantURL := url
		if suffix != "" {
			separator := "?"
			if strings.Contains(variantURL, "?") {
				separator = "&"
			}
			variantURL = variantURL + separator + "name=" + suffix
		}
		sources = append(sources, extract.MediaSource{
			Quality:       label,
			URL:           variantURL,
			MIMEType:      "image/jpeg",
			Container:     "jpg",
			Width:         width,
			Height:        height,
			HasVideo:      false,
			HasAudio:      false,
			IsProgressive: true,
		})
	}
	if originalWidth > 0 && originalHeight > 0 {
		appendSource(formatDimensionLabel(originalWidth, originalHeight)+" (Original)", "orig", originalWidth, originalHeight)
	} else {
		appendSource("Original", "orig", 0, 0)
	}
	if sizes.Large.W > 0 && sizes.Large.H > 0 {
		appendSource(formatDimensionLabel(sizes.Large.W, sizes.Large.H)+" (Large)", "large", sizes.Large.W, sizes.Large.H)
	}
	if sizes.Medium.W > 0 && sizes.Medium.H > 0 {
		appendSource(formatDimensionLabel(sizes.Medium.W, sizes.Medium.H)+" (Medium)", "medium", sizes.Medium.W, sizes.Medium.H)
	}
	if sizes.Small.W > 0 && sizes.Small.H > 0 {
		appendSource(formatDimensionLabel(sizes.Small.W, sizes.Small.H)+" (Small)", "small", sizes.Small.W, sizes.Small.H)
	}
	return sources
}

func mimeTypeFromVariantURL(rawURL string) string {
	lower := strings.ToLower(rawURL)
	switch {
	case strings.Contains(lower, ".m3u8"):
		return "application/vnd.apple.mpegurl"
	case strings.Contains(lower, ".mp4"):
		return "video/mp4"
	default:
		return ""
	}
}

func containerFromVariantURL(rawURL string) string {
	lower := strings.ToLower(rawURL)
	switch {
	case strings.Contains(lower, ".m3u8"):
		return "m3u8"
	case strings.Contains(lower, ".mp4"):
		return "mp4"
	default:
		return ""
	}
}

func filterSources(sources []extract.MediaSource) []extract.MediaSource {
	hasMP4 := false
	for _, source := range sources {
		if source.MIMEType == "video/mp4" {
			hasMP4 = true
			break
		}
	}
	if !hasMP4 {
		return sources
	}
	filtered := make([]extract.MediaSource, 0, len(sources))
	for _, source := range sources {
		if source.MIMEType != "application/vnd.apple.mpegurl" {
			filtered = append(filtered, source)
		}
	}
	if len(filtered) == 0 {
		return sources
	}
	return filtered
}

func twitterSourceLess(left, right extract.MediaSource) bool {
	if qualityRank(left.Quality) != qualityRank(right.Quality) {
		return qualityRank(left.Quality) > qualityRank(right.Quality)
	}
	if left.FileSizeBytes != right.FileSizeBytes {
		return left.FileSizeBytes > right.FileSizeBytes
	}
	return left.URL < right.URL
}

func qualityRank(value string) int {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.TrimSuffix(value, "p")
	var n int
	if _, err := fmt.Sscanf(value, "%d", &n); err == nil && n > 0 {
		return n
	}
	if strings.HasSuffix(value, "kbps") {
		if _, err := fmt.Sscanf(strings.TrimSuffix(value, "kbps"), "%d", &n); err == nil && n > 0 {
			return n / 10
		}
	}
	return 0
}
