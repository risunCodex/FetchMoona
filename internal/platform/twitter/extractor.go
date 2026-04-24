package twitter

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"fetchmoona/internal/extract"
)

var statusPattern = regexp.MustCompile(`/status/(\d+)`)

type Extractor struct{ client *Client }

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
	return &extract.Result{SourceURL: rawURL, Platform: "twitter", ExtractProfile: "native", ContentType: "post", Visibility: "public", Title: strings.TrimSpace(data.Text), Author: extract.Author{Name: data.AuthorName, Handle: data.AuthorHandle}, Engagement: data.Engagement, FileSizeBytes: extract.SumMediaSizes(data.Media), Media: data.Media}, nil
}
