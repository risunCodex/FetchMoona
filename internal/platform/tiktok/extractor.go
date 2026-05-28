package tiktok

import (
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/httputil"
	"fetchmoona/internal/outbound"
)

const apiURL = "https://www.tikwm.com/api/"

// Short-link hosts that redirect to canonical tiktok.com URLs.
var shortLinkHosts = []string{"vt.tiktok.com", "vm.tiktok.com"}

// Extractor extracts media from TikTok videos.
type Extractor struct{ client httputil.Doer }

// NewExtractor creates a new TikTok extractor with the given HTTP client.
func NewExtractor(client httputil.Doer) *Extractor {
	if client == nil {
		client = outbound.NewDefaultHTTPClient()
	}
	return &Extractor{client: client}
}

// Match returns true if the URL is a valid TikTok URL.
func Match(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	return strings.Contains(host, "tiktok.com")
}

func (e *Extractor) Match(rawURL string) bool { return Match(rawURL) }

// Extract extracts media metadata from a TikTok URL.
func (e *Extractor) Extract(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	// First attempt with the original URL.
	result, err := e.callTikwm(ctx, rawURL, opts)
	if err == nil {
		return result, nil
	}

	// If the URL is a short link, resolve it and retry with the canonical URL.
	if isShortLink(rawURL) && ctx.Err() == nil {
		resolved, resolveErr := resolveRedirect(ctx, e.client, rawURL)
		if resolveErr == nil && resolved != rawURL {
			result, retryErr := e.callTikwm(ctx, resolved, opts)
			if retryErr == nil {
				return result, nil
			}
		}
	}

	// Retry once after a brief pause for transient failures.
	if ctx.Err() == nil {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		result, retryErr := e.callTikwm(ctx, rawURL, opts)
		if retryErr == nil {
			return result, nil
		}
	}

	return nil, err
}

func (e *Extractor) callTikwm(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error) {
	form := url.Values{"url": []string{rawURL}, "hd": []string{"1"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, extract.Wrap(extract.KindInternal, "tiktok request init failed", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", extract.DefaultUserAgent)
	if opts.UseAuth && strings.TrimSpace(opts.CookieHeader) != "" && httputil.SameHost(rawURL, apiURL) {
		req.Header.Set("Cookie", opts.CookieHeader)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, extract.Wrap(extract.KindUpstreamFailure, extract.ErrMsgUpstreamFailure, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, extract.Wrap(extract.KindUpstreamFailure, fmt.Sprintf("unexpected tiktok status: %d", resp.StatusCode), nil)
	}
	reader := decodedBody(resp)
	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			ID           string `json:"id"`
			Title        string `json:"title"`
			Duration     int    `json:"duration"`
			Play         string `json:"play"`
			HDPlay       string `json:"hdplay"`
			PlayCount    int64  `json:"play_count"`
			DiggCount    int64  `json:"digg_count"`
			CommentCount int64  `json:"comment_count"`
			ShareCount   int64  `json:"share_count"`
			OriginCover  string `json:"origin_cover"`
			Author       struct {
				Nickname string `json:"nickname"`
				UniqueID string `json:"unique_id"`
			} `json:"author"`
		} `json:"data"`
	}
	if err := json.NewDecoder(reader).Decode(&payload); err != nil {
		return nil, extract.Wrap(extract.KindExtractionFailed, "invalid tiktok payload", err)
	}
	if payload.Code != 0 {
		return nil, extract.WrapCode(extract.KindExtractionFailed, "tiktok_extract_failed", extract.FirstNonEmpty(strings.TrimSpace(payload.Msg), "tiktok extraction failed"), false, nil)
	}
	videoURL := extract.FirstNonEmpty(strings.TrimSpace(payload.Data.HDPlay), strings.TrimSpace(payload.Data.Play))
	if videoURL == "" {
		return nil, extract.WrapCode(extract.KindExtractionFailed, extract.ErrCodeNoMedia, extract.ErrMsgNoMediaFound, false, nil)
	}
	size := httputil.SizeWithDoer(ctx, e.client, videoURL, map[string]string{"Referer": rawURL, "User-Agent": extract.DefaultUserAgent})
	media := []extract.MediaItem{{Index: 0, Type: "video", ThumbnailURL: strings.TrimSpace(payload.Data.OriginCover), FileSizeBytes: size, Sources: []extract.MediaSource{{FormatID: "hd", Quality: "hd", URL: videoURL, Referer: rawURL, Origin: extract.SourceOrigin(rawURL), MIMEType: "video/mp4", Protocol: "https", Container: "mp4", DurationSeconds: float64(payload.Data.Duration), FileSizeBytes: size, HasAudio: true, HasVideo: true, IsProgressive: true}}}}
	return extract.NewResultBuilder(rawURL, "tiktok", "native").
		ContentType("video").
		Title(strings.TrimSpace(payload.Data.Title)).
		Author(strings.TrimSpace(payload.Data.Author.Nickname), strings.TrimSpace(payload.Data.Author.UniqueID)).
		Engagement(payload.Data.PlayCount, payload.Data.DiggCount, payload.Data.CommentCount, payload.Data.ShareCount, 0).
		Media(media).
		Build(), nil
}

func isShortLink(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	for _, short := range shortLinkHosts {
		if host == short {
			return true
		}
	}
	return false
}

func resolveRedirect(ctx context.Context, client httputil.Doer, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", extract.DefaultUserAgent)

	// Use a client that does NOT follow redirects to capture the Location header.
	noRedirectClient := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		location := strings.TrimSpace(resp.Header.Get("Location"))
		if location != "" {
			return location, nil
		}
	}
	// If no redirect, return original.
	return rawURL, nil
}

func decodedBody(resp *http.Response) io.Reader {
	reader := io.Reader(resp.Body)
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))) {
	case "gzip":
		if gz, err := gzip.NewReader(resp.Body); err == nil {
			return gz
		}
	case "deflate":
		if zr, err := zlib.NewReader(resp.Body); err == nil {
			return zr
		}
	}
	return reader
}
