package instagram

import (
	"fmt"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
)

// graphQLMedia mirrors Instagram's GraphQL media response structure.
type graphQLMedia struct {
	ID               string            `json:"id"`
	Shortcode        string            `json:"shortcode"`
	Typename         string            `json:"__typename"`
	DisplayURL       string            `json:"display_url"`
	DisplayResources []displayResource `json:"display_resources"`
	VideoURL         string            `json:"video_url"`
	IsVideo          bool              `json:"is_video"`
	Dimensions       struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"dimensions"`
	VideoViewCount int64 `json:"video_view_count"`
	Caption        struct {
		Edges []struct {
			Node struct {
				Text string `json:"text"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"edge_media_to_caption"`
	PreviewLike struct {
		Count int64 `json:"count"`
	} `json:"edge_media_preview_like"`
	CommentCount struct {
		Count int64 `json:"count"`
	} `json:"edge_media_to_comment"`
	Owner struct {
		Username string `json:"username"`
		FullName string `json:"full_name"`
		ID       string `json:"id"`
	} `json:"owner"`
	Sidecar struct {
		Edges []struct {
			Node graphQLSidecarNode `json:"node"`
		} `json:"edges"`
	} `json:"edge_sidecar_to_children"`
}

type graphQLSidecarNode struct {
	Typename         string            `json:"__typename"`
	DisplayURL       string            `json:"display_url"`
	DisplayResources []displayResource `json:"display_resources"`
	VideoURL         string            `json:"video_url"`
	IsVideo          bool              `json:"is_video"`
	Dimensions       struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"dimensions"`
}

type displayResource struct {
	Src    string `json:"src"`
	Width  int    `json:"config_width"`
	Height int    `json:"config_height"`
}

// internalMediaItem mirrors Instagram's Internal API media response.
type internalMediaItem struct {
	ID            string `json:"id"`
	Code          string `json:"code"`
	MediaType     int    `json:"media_type"`
	VideoVersions []struct {
		Width  int    `json:"width"`
		Height int    `json:"height"`
		URL    string `json:"url"`
	} `json:"video_versions"`
	ImageVersions struct {
		Candidates []struct {
			Width  int    `json:"width"`
			Height int    `json:"height"`
			URL    string `json:"url"`
		} `json:"candidates"`
	} `json:"image_versions2"`
	CarouselMedia []internalMediaItem `json:"carousel_media"`
	User          struct {
		Username string `json:"username"`
		FullName string `json:"full_name"`
		ID       string `json:"id"`
	} `json:"user"`
	Caption struct {
		Text string `json:"text"`
	} `json:"caption"`
	LikeCount    int64 `json:"like_count"`
	CommentCount int64 `json:"comment_count"`
	PlayCount    int64 `json:"play_count"`
	ViewCount    int64 `json:"view_count"`
}

// parseGraphQLMedia converts a GraphQL media struct into an extract.Result.
func parseGraphQLMedia(m graphQLMedia) *extract.Result {
	result := &extract.Result{
		Platform: "instagram",
		PostID:   m.Shortcode,
		Author:   m.Owner.Username,
		AuthorID: m.Owner.ID,
		Media:    []extract.MediaItem{},
	}

	// Caption
	if len(m.Caption.Edges) > 0 {
		result.Title = cleanCaption(m.Caption.Edges[0].Node.Text)
	}
	if result.Title == "" && m.Owner.Username != "" {
		result.Title = fmt.Sprintf("Instagram post by @%s", m.Owner.Username)
	}

	// Sidecar (carousel)
	if strings.Contains(strings.ToLower(m.Typename), "sidecar") && len(m.Sidecar.Edges) > 0 {
		for _, edge := range m.Sidecar.Edges {
			n := edge.Node
			if n.IsVideo && n.VideoURL != "" {
				result.Media = append(result.Media, extract.MediaItem{
					Quality: media.QualityLabel(n.Dimensions.Width, n.Dimensions.Height, true),
					URL:     n.VideoURL,
					Ext:     "mp4",
					Width:   n.Dimensions.Width,
					Height:  n.Dimensions.Height,
				})
			} else {
				bestURL, w, h := bestDisplay(n.DisplayURL, n.DisplayResources, n.Dimensions.Width, n.Dimensions.Height)
				result.Media = append(result.Media, extract.MediaItem{
					Quality: media.QualityLabel(w, h, false),
					URL:     bestURL,
					Ext:     "jpg",
					Width:   w,
					Height:  h,
				})
			}
		}
	} else {
		// Single media
		if m.IsVideo && m.VideoURL != "" {
			result.Media = append(result.Media, extract.MediaItem{
				Quality: media.QualityLabel(m.Dimensions.Width, m.Dimensions.Height, true),
				URL:     m.VideoURL,
				Ext:     "mp4",
				Width:   m.Dimensions.Width,
				Height:  m.Dimensions.Height,
			})
		} else if m.DisplayURL != "" {
			bestURL, w, h := bestDisplay(m.DisplayURL, m.DisplayResources, m.Dimensions.Width, m.Dimensions.Height)
			if bestURL != "" {
				result.Media = append(result.Media, extract.MediaItem{
					Quality: media.QualityLabel(w, h, false),
					URL:     bestURL,
					Ext:     "jpg",
					Width:   w,
					Height:  h,
				})
			}
		}
	}

	// Thumbnail
	if m.DisplayURL != "" {
		result.Thumbnail = m.DisplayURL
	}

	// Content type
	result.ContentType = detectContentType(result.Media)

	// Engagement
	if m.VideoViewCount > 0 {
		result.Engagement.Views = extract.Int64Ptr(m.VideoViewCount)
	}
	if m.PreviewLike.Count > 0 {
		result.Engagement.Likes = extract.Int64Ptr(m.PreviewLike.Count)
	}
	if m.CommentCount.Count > 0 {
		result.Engagement.Comments = extract.Int64Ptr(m.CommentCount.Count)
	}

	return result
}

// parseInternalMedia converts an Internal API media item into an extract.Result.
func parseInternalMedia(item internalMediaItem) *extract.Result {
	result := &extract.Result{
		Platform: "instagram",
		PostID:   item.Code,
		Author:   item.User.Username,
		AuthorID: item.User.ID,
		Title:    cleanCaption(item.Caption.Text),
		Media:    []extract.MediaItem{},
	}

	appendItem := func(mi internalMediaItem) {
		switch mi.MediaType {
		case 2: // Video
			best := bestVideoVersion(mi.VideoVersions)
			if best.URL != "" {
				result.Media = append(result.Media, extract.MediaItem{
					Quality: media.QualityLabel(best.Width, best.Height, true),
					URL:     best.URL,
					Ext:     "mp4",
					Width:   best.Width,
					Height:  best.Height,
				})
			}
		case 1: // Image
			best := bestImageCandidate(mi.ImageVersions.Candidates)
			if best.URL != "" {
				result.Media = append(result.Media, extract.MediaItem{
					Quality: media.QualityLabel(best.Width, best.Height, false),
					URL:     best.URL,
					Ext:     "jpg",
					Width:   best.Width,
					Height:  best.Height,
				})
			}
		}
	}

	if item.MediaType == 8 { // Carousel
		for _, cm := range item.CarouselMedia {
			appendItem(cm)
		}
	} else {
		appendItem(item)
	}

	// Thumbnail from first image candidate
	if len(item.ImageVersions.Candidates) > 0 {
		result.Thumbnail = item.ImageVersions.Candidates[0].URL
	}

	result.ContentType = detectContentType(result.Media)

	views := item.PlayCount
	if views == 0 {
		views = item.ViewCount
	}
	if views > 0 {
		result.Engagement.Views = extract.Int64Ptr(views)
	}
	if item.LikeCount > 0 {
		result.Engagement.Likes = extract.Int64Ptr(item.LikeCount)
	}
	if item.CommentCount > 0 {
		result.Engagement.Comments = extract.Int64Ptr(item.CommentCount)
	}

	return result
}

type videoVer struct {
	URL           string
	Width, Height int
}

func bestVideoVersion(versions []struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	URL    string `json:"url"`
}) videoVer {
	var best videoVer
	for _, v := range versions {
		if v.URL != "" && v.Width >= best.Width {
			best = videoVer{URL: v.URL, Width: v.Width, Height: v.Height}
		}
	}
	return best
}

func bestImageCandidate(candidates []struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	URL    string `json:"url"`
}) videoVer {
	var best videoVer
	for _, c := range candidates {
		if c.URL != "" && c.Width >= best.Width {
			best = videoVer{URL: c.URL, Width: c.Width, Height: c.Height}
		}
	}
	return best
}

func bestDisplay(displayURL string, resources []displayResource, fallbackW, fallbackH int) (string, int, int) {
	best := strings.TrimSpace(displayURL)
	w, h := fallbackW, fallbackH
	for _, r := range resources {
		if r.Src != "" && r.Width > w {
			best = r.Src
			w = r.Width
			h = r.Height
		}
	}
	return best, w, h
}

func detectContentType(items []extract.MediaItem) string {
	if len(items) == 0 {
		return "post"
	}
	if len(items) == 1 {
		if items[0].Ext == "mp4" {
			return "video"
		}
		return "image"
	}
	return "carousel"
}

func cleanCaption(caption string) string {
	title := strings.TrimSpace(caption)
	if title == "" {
		return ""
	}
	// Remove hashtags and mentions for a cleaner title
	fields := strings.Fields(title)
	kept := fields[:0]
	for _, f := range fields {
		if !strings.HasPrefix(f, "#") && !strings.HasPrefix(f, "@") {
			kept = append(kept, f)
		}
	}
	title = strings.Join(kept, " ")
	if len(title) > 100 {
		title = strings.TrimSpace(title[:97]) + "..."
	}
	return title
}
