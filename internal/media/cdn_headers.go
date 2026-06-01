package media

import "strings"

// cdnReferer maps CDN host substrings to the Referer header required for access.
// This is the single source of truth for platform-specific download/probe headers.
var cdnReferer = []struct {
	pattern string
	referer string
}{
	{"pximg.net", "https://www.pixiv.net/"},
	{"tiktokcdn", "https://www.tiktok.com/"},
	{"tiktokv.", "https://www.tiktok.com/"},
	{"fbcdn.net", "https://www.facebook.com/"},
	{"fbvideo", "https://www.facebook.com/"},
	{"cdninstagram.com", "https://www.instagram.com/"},
	{"twimg.com", "https://x.com/"},
	{"pinimg.com", "https://www.pinterest.com/"},
}

// HeadersForCDN returns platform-specific headers (primarily Referer) required
// to download or probe a URL from a known CDN. Returns nil if no special headers
// are needed. Used by both the download engine and the extract probe path.
func HeadersForCDN(rawURL string) map[string]string {
	lower := strings.ToLower(rawURL)
	for _, entry := range cdnReferer {
		if strings.Contains(lower, entry.pattern) {
			return map[string]string{"Referer": entry.referer}
		}
	}
	return nil
}

// ProbeOptsForURL returns ProbeOptions with the appropriate Referer for a CDN URL.
// Convenience wrapper so callers don't need to check HeadersForCDN + build opts manually.
func ProbeOptsForURL(rawURL string) []ProbeOption {
	headers := HeadersForCDN(rawURL)
	if headers == nil {
		return nil
	}
	var opts []ProbeOption
	for k, v := range headers {
		opts = append(opts, WithHeader(k, v))
	}
	return opts
}
