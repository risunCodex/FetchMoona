package ytdlp

import (
	"context"
	"fmt"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx/cookie"
)

// Extractor handles media extraction via yt-dlp subprocess.
// Registered last in the registry — only handles URLs not claimed by native extractors.
type Extractor struct {
	pool *cookie.Pool
}

// NewExtractor creates a yt-dlp extractor with optional cookie pool support.
func NewExtractor(pool *cookie.Pool) *Extractor {
	return &Extractor{pool: pool}
}

// Platform returns the extractor identifier.
func (e *Extractor) Platform() string { return "ytdlp" }

// CanHandle always returns true — yt-dlp is the universal catch-all.
func (e *Extractor) CanHandle(_ string) bool { return true }

// Extract runs yt-dlp to fetch media metadata for the given URL.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*extract.Result, error) {
	if !Available() {
		return nil, extract.Upstream("ytdlp: yt-dlp binary not found in PATH", nil)
	}

	opts := CommandOptions{URL: rawURL}

	// Try to get cookie from pool based on URL domain.
	if e.pool != nil {
		domain := domainFromURL(rawURL)
		if acc, ok := e.pool.Get(domain); ok {
			opts.CookieHeader = acc.RawHeader
		}
	}

	data, err := runCommand(ctx, opts)
	if err != nil {
		return nil, err
	}

	dump, err := decodeDump(data)
	if err != nil {
		return nil, extract.Upstream(fmt.Sprintf("ytdlp: failed to parse output: %v", err), nil)
	}

	result := mapToResult(dump)

	if len(result.Media) == 0 {
		return nil, extract.NoMedia()
	}

	return result, nil
}
