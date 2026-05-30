package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"fetchmoona/internal/cache"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/media"
	"fetchmoona/internal/security"
)

const (
	probeTimeout = 5 * time.Second
	minProbeSize = 200 // bytes — ignore probe results smaller than this
)

// extractHandler handles POST /api/v1/extract.
type extractHandler struct {
	registry *extract.Registry
	cache    *cache.Cache
	client   *httpx.Client
	log      *slog.Logger
}

func newExtractHandler(registry *extract.Registry, c *cache.Cache, client *httpx.Client, log *slog.Logger) *extractHandler {
	return &extractHandler{registry: registry, cache: c, client: client, log: log}
}

type extractRequest struct {
	URL string `json:"url"`
}

func (h *extractHandler) handle(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	var req extractRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "invalid JSON body", elapsed(start))
		return
	}
	if req.URL == "" {
		WriteError(w, http.StatusBadRequest, "bad_request", "url is required", elapsed(start))
		return
	}
	if err := security.ValidateURL(req.URL); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "invalid or blocked URL", elapsed(start))
		return
	}

	// Check cache first.
	cacheKey := cache.Key(req.URL, "")
	if h.cache != nil {
		if cached := h.cache.Get(cacheKey); cached != nil {
			var result extract.Result
			if err := json.Unmarshal(cached, &result); err == nil {
				h.log.Debug("cache hit", slog.String("url", security.RedactURL(req.URL)))
				WriteSuccess(w, &result, elapsed(start))
				return
			}
		}
	}

	result, err := h.registry.Extract(r.Context(), req.URL)
	if err != nil {
		status, code := classifyExtractError(err)
		h.log.Info("extraction failed",
			slog.String("url", security.RedactURL(req.URL)),
			slog.String("error", code),
			slog.Duration("duration", time.Since(start)),
		)
		WriteError(w, status, code, err.Error(), elapsed(start))
		return
	}

	// Enrich media items: parallel HEAD probe for filesize + generate filenames.
	h.enrichMedia(r.Context(), result)

	// Cache successful result.
	if h.cache != nil {
		if data, err := json.Marshal(result); err == nil {
			h.cache.Set(cacheKey, data)
		}
	}

	h.log.Info("extraction ok",
		slog.String("platform", result.Platform),
		slog.Int("media", len(result.Media)),
		slog.Duration("duration", time.Since(start)),
	)
	WriteSuccess(w, result, elapsed(start))
}

// enrichMedia performs parallel HEAD probes for file sizes and generates filenames.
func (h *extractHandler) enrichMedia(ctx context.Context, result *extract.Result) {
	if len(result.Media) == 0 {
		return
	}

	// Parallel HEAD probes for file size.
	var wg sync.WaitGroup
	for i := range result.Media {
		if result.Media[i].FileSize > 0 {
			continue // already has size
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()

			var opts []media.ProbeOption
			if result.Platform == "pixiv" {
				opts = append(opts, media.WithReferer("https://www.pixiv.net/"))
			}

			probe, err := media.Probe(probeCtx, h.client, result.Media[idx].URL, opts...)
			if err == nil && probe.Size > minProbeSize {
				result.Media[idx].FileSize = probe.Size
			}
		}(i)
	}
	wg.Wait()

	// Generate filenames for each media item.
	for i := range result.Media {
		postID := result.PostID
		if len(result.Media) > 1 {
			postID = fmt.Sprintf("%s_%d", result.PostID, i+1)
		}
		result.Media[i].Filename = media.BuildFilename(media.FilenameConfig{
			Author:   result.Author,
			Title:    result.Title,
			PostID:   postID,
			Platform: result.Platform,
			Ext:      result.Media[i].Ext,
		})
	}
}

// classifyExtractError maps an extract error kind to an HTTP status and code.
func classifyExtractError(err error) (int, string) {
	var ee *extract.ExtractError
	if errors.As(err, &ee) {
		switch ee.Kind {
		case extract.KindUnsupported:
			return http.StatusBadRequest, string(ee.Kind)
		case extract.KindBadRequest:
			return http.StatusBadRequest, string(ee.Kind)
		case extract.KindAuthRequired:
			return http.StatusUnauthorized, string(ee.Kind)
		case extract.KindNoMedia:
			return http.StatusNotFound, string(ee.Kind)
		case extract.KindTimeout:
			return http.StatusGatewayTimeout, string(ee.Kind)
		case extract.KindUpstream:
			return http.StatusBadGateway, string(ee.Kind)
		}
	}
	return http.StatusInternalServerError, "internal_error"
}

// elapsed returns milliseconds since start.
func elapsed(start time.Time) int64 {
	return time.Since(start).Milliseconds()
}
