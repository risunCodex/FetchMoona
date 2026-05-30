package ytdlp

import (
	"encoding/json"
	"sort"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
)

// Dump mirrors yt-dlp's --dump-single-json output structure.
type Dump struct {
	ID               string   `json:"id"`
	WebpageURL       string   `json:"webpage_url"`
	WebpageURLDomain string   `json:"webpage_url_domain"`
	OriginalURL      string   `json:"original_url"`
	Extractor        string   `json:"extractor"`
	ExtractorKey     string   `json:"extractor_key"`
	Title            string   `json:"title"`
	Description      string   `json:"description"`
	Uploader         string   `json:"uploader"`
	UploaderID       string   `json:"uploader_id"`
	Thumbnail        string   `json:"thumbnail"`
	URL              string   `json:"url"`
	Ext              string   `json:"ext"`
	Duration         float64  `json:"duration"`
	ViewCount        int64    `json:"view_count"`
	LikeCount        int64    `json:"like_count"`
	CommentCount     int64    `json:"comment_count"`
	RepostCount      int64    `json:"repost_count"`
	Formats          []Format `json:"formats"`
}

// Format represents a single media format from yt-dlp.
type Format struct {
	FormatID       string `json:"format_id"`
	URL            string `json:"url"`
	Ext            string `json:"ext"`
	FormatNote     string `json:"format_note"`
	Resolution     string `json:"resolution"`
	VCodec         string `json:"vcodec"`
	ACodec         string `json:"acodec"`
	Protocol       string `json:"protocol"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	FileSize       int64  `json:"filesize"`
	FileSizeApprox int64  `json:"filesize_approx"`
}

// decodeDump parses yt-dlp JSON output into a Dump struct.
func decodeDump(data []byte) (*Dump, error) {
	var d Dump
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// mapToResult converts a yt-dlp Dump into the unified extract.Result.
func mapToResult(d *Dump) *extract.Result {
	result := &extract.Result{
		Platform:       normalizePlatform(d.Extractor),
		ExtractProfile: extract.ProfileExternal,
		PostID:         d.ID,
		Title:          d.Title,
		Author:         d.Uploader,
		AuthorID:       d.UploaderID,
		Thumbnail:      d.Thumbnail,
		Duration:       d.Duration,
		Media:          []extract.MediaItem{},
	}

	// Engagement stats.
	if d.ViewCount > 0 {
		result.Engagement.Views = extract.Int64Ptr(d.ViewCount)
	}
	if d.LikeCount > 0 {
		result.Engagement.Likes = extract.Int64Ptr(d.LikeCount)
	}
	if d.CommentCount > 0 {
		result.Engagement.Comments = extract.Int64Ptr(d.CommentCount)
	}
	if d.RepostCount > 0 {
		result.Engagement.Shares = extract.Int64Ptr(d.RepostCount)
	}

	// Collect and filter formats.
	items := collectMediaItems(d)
	result.Media = items

	// Content type from media.
	result.ContentType = detectContentType(items)

	return result
}

// collectMediaItems filters, sorts, and maps yt-dlp formats to MediaItems.
// Pairs video-only formats with best audio for auto-merge.
func collectMediaItems(d *Dump) []extract.MediaItem {
	seen := make(map[string]bool)

	// First pass: find best audio-only format.
	var bestAudio *Format
	for i := range d.Formats {
		f := &d.Formats[i]
		if f.URL == "" || isStreamProtocol(f.Protocol, f.URL) {
			continue
		}
		hasVideo := f.VCodec != "" && f.VCodec != "none"
		hasAudio := f.ACodec != "" && f.ACodec != "none"
		if hasAudio && !hasVideo {
			if bestAudio == nil || audioScore(f) > audioScore(bestAudio) {
				bestAudio = f
			}
		}
	}

	type scored struct {
		item  extract.MediaItem
		score int
	}
	var candidates []scored

	// Second pass: collect progressive + video-only (paired with audio).
	for _, f := range d.Formats {
		if f.URL == "" || isStreamProtocol(f.Protocol, f.URL) {
			continue
		}
		if strings.Contains(strings.ToLower(f.FormatNote), "storyboard") {
			continue
		}
		if seen[f.URL] {
			continue
		}
		seen[f.URL] = true

		hasVideo := f.VCodec != "" && f.VCodec != "none"
		hasAudio := f.ACodec != "" && f.ACodec != "none"

		if !hasVideo {
			continue // audio-only handled separately
		}

		size := f.FileSize
		if size <= 0 {
			size = f.FileSizeApprox
		}

		ext := f.Ext
		if ext == "" {
			ext = media.ExtFromURL(f.URL)
		}
		if ext == "" {
			ext = "mp4"
		}

		quality := media.QualityLabel(f.Width, f.Height, true)

		item := extract.MediaItem{
			Quality:  quality,
			URL:      f.URL,
			Ext:      ext,
			Width:    f.Width,
			Height:   f.Height,
			FileSize: size,
		}

		if hasVideo && hasAudio {
			// Progressive — no merge needed.
			item.NeedsMerge = false
		} else if hasVideo && !hasAudio && bestAudio != nil {
			// Video-only — pair with best audio for auto-merge.
			item.NeedsMerge = true
			item.AudioURL = bestAudio.URL
			item.Ext = "mp4" // merge always outputs mp4 regardless of source
		} else {
			// Video-only but no audio available — still include.
			item.NeedsMerge = false
		}

		s := f.Height
		if hasVideo && hasAudio {
			s += 5000 // prefer progressive at same resolution
		}
		if item.NeedsMerge {
			s += 10000 // DASH high-quality > progressive low-quality
		}
		candidates = append(candidates, scored{item: item, score: s})
	}

	// Sort by score descending (best quality first).
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})

	// Deduplicate by quality label (keep best per resolution).
	seenQuality := make(map[string]bool)
	var items []extract.MediaItem
	for _, c := range candidates {
		key := c.item.Quality
		if c.item.NeedsMerge {
			key += "_merge"
		}
		if seenQuality[key] {
			continue
		}
		seenQuality[key] = true
		items = append(items, c.item)
	}

	// Append best audio as standalone option.
	if bestAudio != nil {
		ext := bestAudio.Ext
		if ext == "" {
			ext = "m4a"
		}
		size := bestAudio.FileSize
		if size <= 0 {
			size = bestAudio.FileSizeApprox
		}
		items = append(items, extract.MediaItem{
			Quality:  "audio",
			URL:      bestAudio.URL,
			Ext:      ext,
			FileSize: size,
		})
	}

	// Fallback: if no formats matched, use top-level URL.
	if len(items) == 0 && d.URL != "" {
		ext := d.Ext
		if ext == "" {
			ext = media.ExtFromURL(d.URL)
		}
		if ext == "" {
			ext = "mp4"
		}
		items = append(items, extract.MediaItem{
			Quality: "best",
			URL:     d.URL,
			Ext:     ext,
		})
	}

	return items
}

// audioScore ranks audio formats (higher = better).
func audioScore(f *Format) int {
	score := 0
	size := f.FileSize
	if size <= 0 {
		size = f.FileSizeApprox
	}
	score += int(size / 1024) // prefer larger (higher bitrate)
	// Prefer m4a/mp4 over webm for compatibility.
	if f.Ext == "m4a" || f.Ext == "mp4" {
		score += 1000
	}
	return score
}

// isStreamProtocol returns true for protocols that can't be directly downloaded.
// Note: "dash" with a direct HTTPS URL is still downloadable (common on YouTube).
func isStreamProtocol(proto string, url string) bool {
	lower := strings.ToLower(proto)
	switch lower {
	case "m3u8", "m3u8_native", "mss", "rtmp", "rtsp", "ism":
		return true
	case "dash":
		// YouTube DASH formats have direct HTTPS URLs — still downloadable.
		return !strings.HasPrefix(strings.ToLower(url), "https://")
	}
	return false
}

// normalizePlatform converts yt-dlp extractor names to clean platform identifiers.
func normalizePlatform(extractor string) string {
	name := strings.ToLower(strings.TrimSpace(extractor))
	// Common normalizations.
	switch {
	case strings.Contains(name, "youtube"):
		return "youtube"
	case strings.Contains(name, "reddit"):
		return "reddit"
	case strings.Contains(name, "soundcloud"):
		return "soundcloud"
	case strings.Contains(name, "vimeo"):
		return "vimeo"
	case strings.Contains(name, "bilibili"):
		return "bilibili"
	case strings.Contains(name, "twitch"):
		return "twitch"
	case strings.Contains(name, "dailymotion"):
		return "dailymotion"
	}
	// Strip common suffixes.
	name = strings.TrimSuffix(name, ":tab")
	name = strings.TrimSuffix(name, ":playlist")
	return name
}

// detectContentType determines content type from media items.
func detectContentType(items []extract.MediaItem) string {
	if len(items) == 0 {
		return "post"
	}
	hasVideo := false
	for _, item := range items {
		if item.Ext == "mp4" || item.Ext == "webm" || item.Ext == "mkv" {
			hasVideo = true
			break
		}
	}
	if hasVideo {
		return "video"
	}
	if len(items) > 1 {
		return "carousel"
	}
	return "audio"
}
