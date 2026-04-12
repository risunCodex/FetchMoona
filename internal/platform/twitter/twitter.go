package twitter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/platform/probe"
)

const DefaultSyndicationBaseURL = "https://cdn.syndication.twimg.com/tweet-result"

var statusPattern = regexp.MustCompile(`/status/(\d+)`)

type HTTPGetter interface {
	Get(ctx context.Context, rawURL string, headers map[string]string) (*http.Response, error)
}
type Client struct {
	httpClient HTTPGetter
	baseURL    string
}
type Extractor struct{ client *Client }
type tweetData struct {
	ID, Text, AuthorName, AuthorHandle string
	Engagement                         extract.Engagement
	Media                              []extract.MediaItem
}

func NewClient(httpClient HTTPGetter, baseURL string) *Client {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultSyndicationBaseURL
	}
	return &Client{httpClient: httpClient, baseURL: baseURL}
}
func NewExtractor(client *Client) *Extractor { return &Extractor{client: client} }
func Match(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host != "x.com" && host != "www.x.com" && host != "twitter.com" && host != "www.twitter.com" {
		return false
	}
	return statusPattern.MatchString(parsed.Path)
}
func (e *Extractor) Match(rawURL string) bool { return Match(rawURL) }
func ExtractStatusID(rawURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", fmt.Errorf("parse url: %w", err)
	}
	matches := statusPattern.FindStringSubmatch(parsed.Path)
	if len(matches) != 2 {
		return "", fmt.Errorf("status id not found")
	}
	return matches[1], nil
}
func (c *Client) FetchTweet(ctx context.Context, statusID string, opts extract.ExtractOptions) (*tweetData, error) {
	if c == nil || c.httpClient == nil {
		return nil, extract.Wrap(extract.KindInternal, "twitter client is not configured", nil)
	}
	apiURL := fmt.Sprintf("%s?id=%s&token=0", strings.TrimRight(c.baseURL, "/"), url.QueryEscape(statusID))
	headers := map[string]string{"Accept": "application/json", "Referer": "https://platform.twitter.com/"}
	if opts.UseAuth && opts.CookieHeader != "" && sameHost("https://twitter.com/i/status/"+statusID, apiURL) {
		headers["Cookie"] = opts.CookieHeader
	}
	resp, err := c.httpClient.Get(ctx, apiURL, headers)
	if err != nil {
		return nil, extract.Wrap(extract.KindUpstreamFailure, "twitter upstream request failed", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, extract.Wrap(extract.KindUpstreamFailure, strings.TrimSpace(string(body)), fmt.Errorf("unexpected twitter status: %d", resp.StatusCode))
	}
	return decodeSyndication(resp.Body, statusID)
}
func (e *Extractor) Extract(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	statusID, err := ExtractStatusID(rawURL)
	if err != nil {
		return nil, extract.Wrap(extract.KindInvalidInput, "invalid twitter url", err)
	}
	data, err := e.client.FetchTweet(ctx, statusID, opts)
	if err != nil {
		return nil, err
	}
	data = e.client.enrichSizes(ctx, data, rawURL)
	return &extract.Result{SourceURL: rawURL, Platform: "twitter", ExtractProfile: "native", ContentType: "post", Visibility: "public", Title: strings.TrimSpace(data.Text), Author: extract.Author{Name: data.AuthorName, Handle: data.AuthorHandle}, Engagement: data.Engagement, FileSizeBytes: sumMediaSizes(data.Media), Media: data.Media}, nil
}

func (c *Client) enrichSizes(ctx context.Context, data *tweetData, referer string) *tweetData {
	if c == nil || c.httpClient == nil || data == nil {
		return data
	}
	for i := range data.Media {
		for j := range data.Media[i].Sources {
			source := &data.Media[i].Sources[j]
			size := probe.SizeWithGetter(ctx, c.httpClient, source.URL, map[string]string{"Referer": referer})
			source.FileSizeBytes = size
			data.Media[i].FileSizeBytes += size
		}
	}
	return data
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
			VideoInfo     struct {
				Variants []struct {
					Bitrate int    `json:"bitrate"`
					URL     string `json:"url"`
				} `json:"variants"`
			} `json:"video_info"`
		} `json:"media_details"`
		MediaDetailsCamel []struct {
			Type          string `json:"type"`
			MediaURLHTTPS string `json:"media_url_https"`
			VideoInfo     struct {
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
			VideoInfo     struct {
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
			items = append(items, extract.MediaItem{Index: len(items), Type: "image", ThumbnailURL: url, Sources: []extract.MediaSource{{Quality: "original", URL: url, MIMEType: "image/jpeg", Container: "jpg"}}})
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
				sources = append(sources, extract.MediaSource{Quality: qualityFromBitrate(variant.Bitrate), URL: variantURL, MIMEType: mimeTypeFromVariantURL(variantURL), Container: containerFromVariantURL(variantURL), HasVideo: true, HasAudio: strings.Contains(strings.ToLower(variantURL), ".mp4"), IsProgressive: strings.Contains(strings.ToLower(variantURL), ".mp4")})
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
	return &tweetData{ID: statusID, Text: firstNonEmpty(strings.TrimSpace(payload.FullText), strings.TrimSpace(payload.Text)), AuthorName: strings.TrimSpace(payload.User.Name), AuthorHandle: strings.TrimSpace(payload.User.ScreenName), Engagement: extract.Engagement{Likes: sanitizeStat(payload.FavoriteCount), Comments: sanitizeStat(comments), Shares: sanitizeStat(payload.RetweetCount)}, Media: items}, nil
}
func qualityFromBitrate(bitrate int) string {
	if bitrate <= 0 {
		return "default"
	}
	bitrateMbps := bitrate / 1_000_000
	switch {
	case bitrateMbps >= 8:
		return "1440p"
	case bitrateMbps >= 5:
		return "1080p"
	case bitrateMbps >= 2:
		return "720p"
	case bitrateMbps >= 1:
		return "480p"
	default:
		return fmt.Sprintf("%dkbps", bitrate/1000)
	}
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
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func sameHost(a, b string) bool {
	pa, errA := url.Parse(strings.TrimSpace(a))
	pb, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(pa.Hostname()), strings.TrimSpace(pb.Hostname()))
}

func sumMediaSizes(items []extract.MediaItem) int64 {
	var total int64
	for _, item := range items {
		total += item.FileSizeBytes
	}
	return total
}

func sanitizeStat(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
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
	if strings.HasSuffix(value, "p") {
		value = strings.TrimSuffix(value, "p")
	}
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
