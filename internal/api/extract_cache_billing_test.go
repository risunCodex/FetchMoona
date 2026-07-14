package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/cache"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cacheTestExtractor struct {
	result *extract.Result
	calls  int
}

func (e *cacheTestExtractor) Platform() string      { return "test" }
func (e *cacheTestExtractor) CanHandle(string) bool { return true }
func (e *cacheTestExtractor) Extract(context.Context, string) (*extract.Result, error) {
	e.calls++
	return e.result, nil
}

func TestExtractBilling_ValidatedCacheHitIsFree(t *testing.T) {
	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "bytes=0-0", r.Header.Get("Range"))
		w.Header().Set("Content-Range", "bytes 0-0/1024")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte{0})
	}))
	defer mediaServer.Close()

	cached := &extract.Result{Platform: "test", Media: []extract.MediaItem{{URL: mediaServer.URL + "/video"}, {URL: mediaServer.URL + "/video2", AudioURL: mediaServer.URL + "/audio"}}}
	handler, store, extractor := cacheBillingHandler(t, cached, cached)
	rec := serveAuthenticatedExtract(handler)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, store.consumes)
	assert.Empty(t, store.events)
	assert.Zero(t, extractor.calls)
}

func TestExtractBilling_StaleCacheIsEvictedRefreshedAndBilled(t *testing.T) {
	staleServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer staleServer.Close()
	freshServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-0/2048")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte{0})
	}))
	defer freshServer.Close()

	cached := &extract.Result{Platform: "test", Media: []extract.MediaItem{{URL: staleServer.URL + "/expired"}}}
	fresh := &extract.Result{Platform: "test", Media: []extract.MediaItem{{URL: freshServer.URL + "/fresh"}}}
	handler, store, extractor := cacheBillingHandler(t, cached, fresh)
	rec := serveAuthenticatedExtract(handler)

	assert.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, store.consumes, 1)
	assert.Equal(t, "extract", store.consumes[0].Operation)
	require.Len(t, store.events, 1)
	assert.Equal(t, 1, store.events[0].Cost)
	assert.Equal(t, 1, extractor.calls)
	assert.Contains(t, rec.Body.String(), freshServer.URL+"/fresh")
}

func cacheBillingHandler(t *testing.T, cached, fresh *extract.Result) (http.Handler, *fakeAccountBillingStore, *cacheTestExtractor) {
	t.Helper()
	const sourceURL = "https://example.com/post"
	c, err := cache.New("", time.Hour, 4)
	require.NoError(t, err)
	data, err := json.Marshal(cached)
	require.NoError(t, err)
	c.Set(cache.Key(sourceURL, ""), data)

	extractor := &cacheTestExtractor{result: fresh}
	registry := extract.NewRegistry(time.Second, extractor)
	client := httpx.NewClient(httpx.WithAllowPrivate(), httpx.WithTimeout(2*time.Second))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	extractHandler := newExtractHandler(registry, c, client, logger, NewCircuitBreaker())
	store := &fakeAccountBillingStore{resolved: accounts.ResolvedAPIKey{
		APIKey: accounts.APIKey{ID: uuid.NewString()}, Account: accounts.Account{ID: uuid.NewString()},
	}}
	store.resolved.APIKey.AccountID = store.resolved.Account.ID
	billing := testAccountBilling(t, store)
	validator := func(r *http.Request) bool {
		if !validateBillableExtract(r) {
			return false
		}
		extractHandler.prepareValidCache(r)
		return true
	}
	return billing.PublicBill("extract", validator)(TimedHandler(extractHandler.handle)), store, extractor
}

func serveAuthenticatedExtract(handler http.Handler) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(`{"url":"https://example.com/post"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-API-Key", "valid")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}
