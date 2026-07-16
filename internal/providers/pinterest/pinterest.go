package pinterest

import (
	"context"
	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

var urlPattern = regexp.MustCompile(`pin(?:terest)?\.(?:com|it)/(?:pin/)?([\w-]+)`)

// Extractor extracts media from Pinterest pins.
type Extractor struct {
	client *browser.Client
}

// NewExtractor creates a Pinterest extractor. The cookie pool is unused.
func NewExtractor(client *browser.Client, _ *browser.Pool) *Extractor {
	return &Extractor{client: client}
}

// Platform returns the platform name.
func (e *Extractor) Platform() string { return "pinterest" }

// CanHandle reports whether the URL is a Pinterest URL.
func (e *Extractor) CanHandle(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "pinterest.com" ||
		strings.HasSuffix(host, ".pinterest.com") ||
		strings.HasSuffix(host, "pinterest.co.uk") ||
		host == "pin.it" ||
		strings.Contains(host, ".pinterest.")
}

// Extract fetches and parses the Pinterest pin page.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*downloader.Result, error) {
	body, finalURL, err := e.client.Get(rawURL).
		Header("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8").
		FetchHTML(ctx)
	if err != nil {
		return nil, downloader.Upstream("pinterest fetch failed", err)
	}

	result, err := parsePinterest(body)
	if err != nil {
		return nil, err
	}

	if result.PostID == "" {
		if m := rePinID.FindStringSubmatch(finalURL); len(m) >= 2 {
			result.PostID = m[1]
		}
	}
	return result, nil
}

var (
	reOgImage     = regexp.MustCompile(`<meta\s+(?:property|name)="og:image"\s+content="([^"]*)"`)
	reOgVideo     = regexp.MustCompile(`<meta\s+(?:property|name)="og:video"\s+content="([^"]*)"`)
	reOgTitle     = regexp.MustCompile(`<meta\s+(?:property|name)="og:title"\s+content="([^"]*)"`)
	reOgDesc      = regexp.MustCompile(`<meta\s+(?:property|name)="og:description"\s+content="([^"]*)"`)
	reVideoMP4    = regexp.MustCompile(`"url"\s*:\s*"(https://[^"]*\.mp4[^"]*)"`)
	reV1Video     = regexp.MustCompile(`https://v1\.pinimg\.com/videos/[^"'\s<>]+\.mp4`)
	reOriginals   = regexp.MustCompile(`https://i\.pinimg\.com/originals/[^"'\s<>]+\.(?:jpg|jpeg|png|webp|gif)`)
	re736x        = regexp.MustCompile(`https://i\.pinimg\.com/736x/[^"'\s<>]+\.(?:jpg|jpeg|png|webp|gif)`)
	rePinID       = regexp.MustCompile(`/pin/(\d+)`)
	rePWSDataOrig = regexp.MustCompile(`"orig"\s*:\s*\{[^}]*?"url"\s*:\s*"([^"]+)"`)
)

// parsePinterest extracts media from a Pinterest pin page.
func parsePinterest(body string) (*downloader.Result, error) {
	result := &downloader.Result{Platform: "pinterest", Media: []downloader.MediaItem{}}

	// Title
	if m := reOgTitle.FindStringSubmatch(body); len(m) >= 2 {
		result.Title = downloader.HTMLUnescape(m[1])
	}
	if result.Title == "" {
		if m := reOgDesc.FindStringSubmatch(body); len(m) >= 2 {
			result.Title = downloader.HTMLUnescape(m[1])
		}
	}

	// Pin ID
	if m := rePinID.FindStringSubmatch(body); len(m) >= 2 {
		result.PostID = m[1]
	}

	// Video first — check JSON "url" pattern and direct v1.pinimg.com scan
	if vids := reVideoMP4.FindAllStringSubmatch(body, -1); len(vids) > 0 {
		seen := make(map[string]bool)
		for _, v := range vids {
			u := strings.ReplaceAll(v[1], `\/`, `/`)
			if seen[u] {
				continue
			}
			seen[u] = true
			result.Media = append(result.Media, downloader.MediaItem{Quality: videoQuality(u), URL: u, Ext: "mp4"})
		}
	}
	// Also scan for v1.pinimg.com/videos/ URLs (broader, catches more variants)
	if len(result.Media) == 0 {
		v1vids := downloader.DedupeStrings(reV1Video.FindAllString(body, -1))
		// Sort: prefer 720w > 540w > 240w (higher first)
		sortVideosByQuality(v1vids)
		for _, u := range v1vids {
			result.Media = append(result.Media, downloader.MediaItem{Quality: videoQuality(u), URL: u, Ext: "mp4"})
		}
	}
	if len(result.Media) > 0 {
		result.ContentType = "video"
		if m := reOgImage.FindStringSubmatch(body); len(m) >= 2 && m[1] != "" {
			result.Thumbnail = downloader.HTMLUnescape(m[1])
		}
		return result, nil
	}

	// Images: priority order
	// 1. __PWS_DATA__ "orig" (highest quality structured data)
	if m := rePWSDataOrig.FindStringSubmatch(body); len(m) >= 2 {
		u := strings.ReplaceAll(m[1], `\/`, `/`)
		result.Media = append(result.Media, downloader.MediaItem{Quality: "original", URL: u, Ext: downloader.ExtOrDefault(u, "jpg")})
	}

	// 2. og:image upgraded to originals/ (guaranteed to be this pin's image)
	if len(result.Media) == 0 {
		if m := reOgImage.FindStringSubmatch(body); len(m) >= 2 && m[1] != "" {
			u := downloader.HTMLUnescape(m[1])
			// Upgrade resolution to originals
			u = strings.Replace(u, "/236x/", "/originals/", 1)
			u = strings.Replace(u, "/474x/", "/originals/", 1)
			u = strings.Replace(u, "/736x/", "/originals/", 1)
			result.Media = append(result.Media, downloader.MediaItem{
				Quality: "original",
				URL:     u,
				Ext:     downloader.ExtOrDefault(u, "jpg"),
			})
		}
	}

	// 3. Direct originals/ URLs from page body (less reliable — may pick related pins)
	if len(result.Media) == 0 {
		originals := downloader.DedupeStrings(reOriginals.FindAllString(body, -1))
		if len(originals) > 0 {
			result.Media = append(result.Media, downloader.MediaItem{
				Quality: "original",
				URL:     originals[0],
				Ext:     downloader.ExtOrDefault(originals[0], "png"),
			})
		}
	}

	// 4. 736x URLs (medium quality, very common)
	if len(result.Media) == 0 {
		medium := downloader.DedupeStrings(re736x.FindAllString(body, -1))
		if len(medium) > 0 {
			u := strings.Replace(medium[0], "/736x/", "/originals/", 1)
			result.Media = append(result.Media, downloader.MediaItem{
				Quality: "original",
				URL:     u,
				Ext:     downloader.ExtOrDefault(u, "jpg"),
			})
		}
	}

	if len(result.Media) == 0 {
		return nil, downloader.NoMedia()
	}
	result.ContentType = "image"
	// Set thumbnail for images from og:image
	if m := reOgImage.FindStringSubmatch(body); len(m) >= 2 && m[1] != "" {
		result.Thumbnail = downloader.HTMLUnescape(m[1])
	}
	return result, nil
}

// videoQuality extracts a quality label from a Pinterest video URL.
func videoQuality(u string) string {
	if q := downloader.QualityFromURL(u); q != "" {
		return q
	}
	return "best"
}

// sortVideosByQuality sorts video URLs by quality descending (720 > 540 > 240).
func sortVideosByQuality(urls []string) {
	score := func(u string) int {
		lower := strings.ToLower(u)
		if strings.Contains(lower, "_720w") {
			return 720
		}
		if strings.Contains(lower, "_540w") {
			return 540
		}
		if strings.Contains(lower, "_240w") {
			return 240
		}
		return 100
	}
	sort.Slice(urls, func(i, j int) bool {
		return score(urls[i]) > score(urls[j])
	})
}
