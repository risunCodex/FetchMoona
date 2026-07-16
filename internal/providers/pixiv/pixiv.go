package pixiv

import (
	"context"
	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const referer = "https://www.pixiv.net/"

var urlPattern = regexp.MustCompile(`pixiv\.net/(?:en/)?artworks/(\d+)`)

// Extractor extracts images from Pixiv artworks via the public AJAX API.
type Extractor struct {
	client *browser.Client
}

// NewExtractor creates a Pixiv extractor. The cookie pool is unused (public API).
func NewExtractor(client *browser.Client, _ *browser.Pool) *Extractor {
	return &Extractor{client: client}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "pixiv" }

// CanHandle reports whether the URL is a Pixiv artwork URL.
func (e *Extractor) CanHandle(rawURL string) bool {
	return urlPattern.MatchString(rawURL)
}

// Extract fetches illust metadata and page image URLs.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*downloader.Result, error) {
	matches := urlPattern.FindStringSubmatch(rawURL)
	if len(matches) < 2 {
		return nil, downloader.BadRequest("invalid pixiv URL")
	}
	illustID := matches[1]

	// Fetch illust metadata.
	metaURL := fmt.Sprintf("https://www.pixiv.net/ajax/illust/%s", illustID)
	metaBody, err := e.client.Get(metaURL).
		Referer(referer).
		Header("Accept", "application/json").
		Header("x-user-id", "0").
		FetchJSON(ctx)
	if err != nil {
		return nil, downloader.Upstream("pixiv illust request failed", err)
	}
	if strings.Contains(metaBody, `"error":true`) {
		return nil, downloader.AuthRequired()
	}

	result := parseIllustMeta(metaBody)
	if result.PostID == "" {
		result.PostID = illustID
	}

	// Fetch original page URLs.
	pagesURL := fmt.Sprintf("https://www.pixiv.net/ajax/illust/%s/pages", illustID)
	pagesBody, err := e.client.Get(pagesURL).
		Referer(referer).
		Header("Accept", "application/json").
		Header("x-user-id", "0").
		FetchJSON(ctx)
	if err != nil {
		return nil, downloader.Upstream("pixiv pages request failed", err)
	}

	thumbnail, media := parsePages(pagesBody)
	if len(media) == 0 {
		return nil, downloader.NoMedia()
	}
	result.Media = media
	if len(media) > 1 {
		result.ContentType = "carousel"
	}
	result.Thumbnail = thumbnail
	return result, nil
}

var (
	reIllustTitle = regexp.MustCompile(`"illustTitle"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reUserName    = regexp.MustCompile(`"userName"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reUserID      = regexp.MustCompile(`"userId"\s*:\s*"(\d+)"`)
	reIllustID    = regexp.MustCompile(`"illustId"\s*:\s*"(\d+)"`)
	reIllustType  = regexp.MustCompile(`"illustType"\s*:\s*(\d+)`)
	rePageCount   = regexp.MustCompile(`"pageCount"\s*:\s*(\d+)`)
	reWidth       = regexp.MustCompile(`"width"\s*:\s*(\d+)`)
	reHeight      = regexp.MustCompile(`"height"\s*:\s*(\d+)`)
	reViewCount   = regexp.MustCompile(`"viewCount"\s*:\s*(\d+)`)
	reBookmarkCnt = regexp.MustCompile(`"bookmarkCount"\s*:\s*(\d+)`)
	reLikeCount   = regexp.MustCompile(`"likeCount"\s*:\s*(\d+)`)
	reCommentCnt  = regexp.MustCompile(`"commentCount"\s*:\s*(\d+)`)
	reOriginalURL = regexp.MustCompile(`"original"\s*:\s*"([^"]*)"`)
	reRegularURL  = regexp.MustCompile(`"regular"\s*:\s*"([^"]*)"`)
)

// parseIllustMeta parses the /ajax/illust/{id} response for metadata.
func parseIllustMeta(body string) *downloader.Result {
	result := &downloader.Result{Platform: "pixiv", Media: []downloader.MediaItem{}}

	if m := reIllustTitle.FindStringSubmatch(body); len(m) >= 2 {
		result.Title = downloader.UnescapeJSON(m[1])
	}
	if m := reUserName.FindStringSubmatch(body); len(m) >= 2 {
		result.Author = downloader.UnescapeJSON(m[1])
	}
	if m := reUserID.FindStringSubmatch(body); len(m) >= 2 {
		result.AuthorID = m[1]
	}
	if m := reIllustID.FindStringSubmatch(body); len(m) >= 2 {
		result.PostID = m[1]
	}
	if m := reIllustType.FindStringSubmatch(body); len(m) >= 2 {
		switch m[1] {
		case "2":
			result.ContentType = "ugoira"
		default:
			result.ContentType = "image"
		}
	} else {
		result.ContentType = "image"
	}

	result.Engagement.Views = downloader.ParseRegexInt64(reViewCount, body)
	result.Engagement.Likes = downloader.ParseRegexInt64(reLikeCount, body)
	if result.Engagement.Likes == nil {
		result.Engagement.Likes = downloader.ParseRegexInt64(reBookmarkCnt, body)
	}
	result.Engagement.Comments = downloader.ParseRegexInt64(reCommentCnt, body)

	return result
}

// pageEntry represents a single page in the /pages response.
type pageEntry struct {
	Original string
	Regular  string
	Width    int
	Height   int
}

// parsePages parses the /ajax/illust/{id}/pages response.
// Returns the thumbnail (regular URL of first page) and media items with dimensions.
func parsePages(body string) (string, []downloader.MediaItem) {
	pages := parsePagesRaw(body)
	if len(pages) == 0 {
		return "", nil
	}

	thumbnail := pages[0].Regular
	if thumbnail == "" {
		thumbnail = pages[0].Original
	}

	var items []downloader.MediaItem
	seen := make(map[string]bool)
	for _, p := range pages {
		if p.Original == "" || seen[p.Original] {
			continue
		}
		seen[p.Original] = true

		quality := "original"
		if p.Width > 0 && p.Height > 0 {
			quality = strconv.Itoa(p.Width) + "x" + strconv.Itoa(p.Height)
		}

		items = append(items, downloader.MediaItem{
			Quality: quality,
			URL:     p.Original,
			Ext:     downloader.ExtOrDefault(p.Original, "jpg"),
			Width:   p.Width,
			Height:  p.Height,
		})
	}
	return thumbnail, items
}

// parsePagesRaw extracts page entries from the JSON body using regex.
// Each page block contains urls.original, urls.regular, width, height.
func parsePagesRaw(body string) []pageEntry {
	originals := reOriginalURL.FindAllStringSubmatchIndex(body, -1)
	if len(originals) == 0 {
		return nil
	}

	pages := make([]pageEntry, 0, len(originals))
	for i, loc := range originals {
		originalURL := downloader.UnescapeJSON(body[loc[2]:loc[3]])

		// Determine the search region for this page entry.
		start := loc[0]
		end := len(body)
		if i+1 < len(originals) {
			end = originals[i+1][0]
		}
		region := body[start:end]

		// Find regular URL (search backwards from original in the same urls block).
		var regularURL string
		// Search in the region before this original (same urls block).
		preRegion := body[max(0, start-500):start]
		if m := reRegularURL.FindStringSubmatch(preRegion); len(m) >= 2 {
			regularURL = downloader.UnescapeJSON(m[1])
		}

		// Find width/height after the original URL in this page block.
		var w, h int
		if m := reWidth.FindStringSubmatch(region); len(m) >= 2 {
			w, _ = strconv.Atoi(m[1])
		}
		if m := reHeight.FindStringSubmatch(region); len(m) >= 2 {
			h, _ = strconv.Atoi(m[1])
		}

		pages = append(pages, pageEntry{
			Original: originalURL,
			Regular:  regularURL,
			Width:    w,
			Height:   h,
		})
	}
	return pages
}
