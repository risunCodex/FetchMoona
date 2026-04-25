package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
	"fetchmoona/internal/netutil"
	"fetchmoona/internal/storage"
)

type cacheStatsStub struct{ stats extract.CacheStats }

func (s cacheStatsStub) Stats() extract.CacheStats { return s.stats }

type guardStub struct{ err error }

func (g guardStub) Validate(context.Context, string) (*url.URL, error) {
	if g.err != nil {
		return nil, g.err
	}
	return url.Parse("https://example.com")
}

func (g guardStub) ValidateForPlatform(context.Context, string, string) (*url.URL, error) {
	if g.err != nil {
		return nil, g.err
	}
	return url.Parse("https://example.com")
}

type downloadStub struct{}

func (downloadStub) Download(ctx context.Context, req media.DownloadRequest, update func(storage.JobUpdate)) (*media.DownloadResult, error) {
	if update != nil {
		update(storage.JobUpdate{Message: "downloading stub"})
	}
	file, err := os.CreateTemp("", "api-download-stub-*.bin")
	if err != nil {
		return nil, err
	}
	path := file.Name()
	if _, err := file.Write([]byte("demo")); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	return &media.DownloadResult{FilePath: path, Filename: "demo.bin", ContentType: "application/octet-stream", ContentBytes: 4}, nil
}

type mergeStub struct{}

func (mergeStub) Merge(ctx context.Context, req media.MergeRequest, update func(storage.JobUpdate)) (*media.MergeResult, error) {
	if update != nil {
		update(storage.JobUpdate{Message: "merging stub"})
	}
	file, err := os.CreateTemp("", "api-merge-stub-*.mp4")
	if err != nil {
		return nil, err
	}
	path := file.Name()
	if _, err := file.Write([]byte("merge")); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	return &media.MergeResult{FilePath: path, Filename: "merged.mp4", ContentType: "video/mp4", ContentBytes: 5, SelectionMode: "progressive"}, nil
}

type convertStub struct{}

func (convertStub) Convert(context.Context, media.ConvertRequest) (*media.ConvertResult, error) {
	file, err := os.CreateTemp("", "api-convert-stub-*.mp3")
	if err != nil {
		return nil, err
	}
	path := file.Name()
	if _, err := file.Write([]byte("audio")); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	return &media.ConvertResult{FilePath: path, Filename: "audio.mp3", ContentType: "audio/mpeg", ContentBytes: 5}, nil
}

type extractStub struct{}

func (extractStub) Extract(context.Context, string, extract.ExtractOptions) (*extract.Result, error) {
	return &extract.Result{Platform: "generic", ExtractProfile: "generic", ContentType: "post", Media: []extract.MediaItem{}}, nil
}

type audioExtractStub struct{}

func (audioExtractStub) Extract(context.Context, string, extract.ExtractOptions) (*extract.Result, error) {
	return &extract.Result{Platform: "soundcloud", ExtractProfile: "generic", ContentType: "audio", Filename: "track.mp3", Media: []extract.MediaItem{{Type: "audio", Sources: []extract.MediaSource{{URL: "https://cdn.example.com/track.mp3", Container: "mp3", Protocol: "https", Referer: "https://soundcloud.com/demo", Origin: "https://soundcloud.com", HasAudio: true}}}}}, nil
}

type hlsAudioExtractStub struct{}

func (hlsAudioExtractStub) Extract(context.Context, string, extract.ExtractOptions) (*extract.Result, error) {
	return &extract.Result{Platform: "soundcloud", ExtractProfile: "generic", ContentType: "audio", Filename: "track.m4a", Media: []extract.MediaItem{{Type: "audio", Sources: []extract.MediaSource{{URL: "https://cdn.example.com/track/playlist.m3u8", Container: "m4a", Protocol: "m3u8_native", Referer: "https://soundcloud.com/demo", Origin: "https://soundcloud.com", HasAudio: true}}}}}, nil
}

func TestExtractErrorIncludesRequestMetadata(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), nil, nil, nil, nil, RouterOptions{Health: HealthOptions{}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(`{"url":"https://example.com"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var payload struct {
		Success        bool  `json:"success"`
		ResponseTimeMS int64 `json:"response_time_ms"`
		Error          struct {
			Kind      string `json:"kind"`
			Code      string `json:"code"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if payload.Success {
		t.Fatal("expected unsuccessful response")
	}
	if payload.Error.Kind != string(extract.KindInternal) {
		t.Fatalf("kind = %q, want internal", payload.Error.Kind)
	}
	if payload.Error.Code != "extract_service_unavailable" {
		t.Fatalf("code = %q, want extract_service_unavailable", payload.Error.Code)
	}
	if payload.Error.RequestID == "" {
		t.Fatal("expected request_id")
	}
	if payload.ResponseTimeMS < 0 {
		t.Fatalf("response_time_ms = %d", payload.ResponseTimeMS)
	}
}

func TestHealthIncludesDependencyAndCacheData(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), nil, nil, nil, nil, RouterOptions{Health: HealthOptions{
		Dependencies: map[string]string{"yt_dlp": "ok", "ffmpeg": "unavailable"},
		Cache:        cacheStatsStub{stats: extract.CacheStats{Entries: 3, BytesUsed: 4096}},
		ActiveJobs:   func() int { return 2 },
	}})
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var payload struct {
		Success        bool  `json:"success"`
		ResponseTimeMS int64 `json:"response_time_ms"`
		Data           struct {
			Jobs struct {
				Active int `json:"active"`
			} `json:"jobs"`
			Cache struct {
				Entries        int    `json:"entries"`
				BytesUsed      int64  `json:"bytes_used"`
				BytesUsedHuman string `json:"bytes_used_human"`
			} `json:"cache"`
			Dependencies map[string]string `json:"dependencies"`
			System       struct {
				RAM struct {
					Total string `json:"total"`
				} `json:"ram"`
			} `json:"system"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if !payload.Success {
		t.Fatal("expected success response")
	}
	if payload.Data.Jobs.Active != 2 {
		t.Fatalf("active jobs = %d, want 2", payload.Data.Jobs.Active)
	}
	if payload.Data.Cache.Entries != 3 || payload.Data.Cache.BytesUsed != 4096 {
		t.Fatalf("cache = %#v", payload.Data.Cache)
	}
	if payload.Data.Cache.BytesUsedHuman == "" {
		t.Fatal("expected human-readable cache size")
	}
	if payload.Data.System.RAM.Total == "" {
		t.Fatal("expected human-readable ram total")
	}
	if payload.Data.Dependencies["yt_dlp"] != "ok" || payload.Data.Dependencies["ffmpeg"] != "unavailable" {
		t.Fatalf("dependencies = %#v", payload.Data.Dependencies)
	}
	if payload.ResponseTimeMS < 0 {
		t.Fatalf("response_time_ms = %d", payload.ResponseTimeMS)
	}
}

func TestExtractResponseIncludesExtractProfileAndResponseTime(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), extractStub{}, nil, nil, nil, RouterOptions{Health: HealthOptions{}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(`{"url":"https://example.com"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var payload struct {
		Success        bool  `json:"success"`
		ResponseTimeMS int64 `json:"response_time_ms"`
		Data           struct {
			ExtractProfile string `json:"extract_profile"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Success {
		t.Fatal("expected success response")
	}
	if payload.Data.ExtractProfile != "generic" {
		t.Fatalf("extract_profile = %q, want generic", payload.Data.ExtractProfile)
	}
	if payload.ResponseTimeMS < 0 {
		t.Fatalf("response_time_ms = %d", payload.ResponseTimeMS)
	}
}

func TestBuildExtractResponseUsesSourceMetadataAndMediaShape(t *testing.T) {
	result := &extract.Result{
		SourceURL:      "https://example.com/post",
		Platform:       "facebook",
		ExtractProfile: "native",
		ContentType:    "image",
		Visibility:     "public",
		Title:          "Demo",
		Author:         extract.Author{Name: "Author"},
		Filename:       "demo.jpg",
		Media: []extract.MediaItem{{
			Index:        0,
			Type:         "image",
			ThumbnailURL: "https://image.example.com/thumb.jpg",
			Sources: []extract.MediaSource{
				{URL: "https://image.example.com/thumb.jpg", FileSizeBytes: 1024, StreamProfile: extract.StreamProfileImage},
			},
		}},
	}
	payload := buildExtractResponse(result)
	if payload.URL != result.SourceURL || payload.Platform != "facebook" || payload.ExtractProfile != "native" || payload.ContentType != "image" {
		t.Fatalf("fields = %#v", payload)
	}
	if payload.Title != "Demo" || payload.Author.Name != "Author" || payload.Filename != "demo.jpg" || payload.ThumbnailURL != "https://image.example.com/thumb.jpg" || payload.Visibility != "public" {
		t.Fatalf("metadata fields = %#v", payload)
	}
	if len(payload.Media) != 1 || payload.Media[0].Type != "image" {
		t.Fatalf("media = %#v", payload.Media)
	}
	if payload.Media[0].Sources[0].StreamProfile != extract.StreamProfileImage {
		t.Fatalf("stream profile = %q, want %q", payload.Media[0].Sources[0].StreamProfile, extract.StreamProfileImage)
	}
}

func TestBuildExtractResponseKeepsMediaWithZeroKnownFileSize(t *testing.T) {
	result := &extract.Result{
		SourceURL:      "https://example.com/post",
		Platform:       "youtube",
		ExtractProfile: "generic",
		ContentType:    "post",
		Media: []extract.MediaItem{
			{
				Index: 0,
				Type:  "video",
				Sources: []extract.MediaSource{
					{URL: "https://cdn.example.com/no-size.mp4", FileSizeBytes: 0},
				},
			},
			{
				Index: 1,
				Type:  "video",
				Sources: []extract.MediaSource{
					{URL: "https://cdn.example.com/known-size.mp4", FileSizeBytes: 2048},
					{URL: "https://cdn.example.com/unknown-size.mp4", FileSizeBytes: 0},
				},
			},
		},
	}

	payload := buildExtractResponse(result)
	if len(payload.Media) != 2 {
		t.Fatalf("media length = %d, want 2", len(payload.Media))
	}
	if payload.Media[0].Index != 0 {
		t.Fatalf("media[0].index = %d, want 0", payload.Media[0].Index)
	}
	if len(payload.Media[0].Sources) != 1 {
		t.Fatalf("sources length = %d, want 1", len(payload.Media[0].Sources))
	}
	if payload.Media[0].Sources[0].FileSizeBytes != 0 {
		t.Fatalf("source size = %d, want 0", payload.Media[0].Sources[0].FileSizeBytes)
	}
	if payload.Media[0].FileSizeBytes != 0 {
		t.Fatalf("item size = %d, want 0", payload.Media[0].FileSizeBytes)
	}
	if payload.Media[1].Index != 1 {
		t.Fatalf("media[1].index = %d, want 1", payload.Media[1].Index)
	}
	if len(payload.Media[1].Sources) != 2 {
		t.Fatalf("sources length = %d, want 2", len(payload.Media[1].Sources))
	}
	if payload.Media[1].FileSizeBytes != 2048 {
		t.Fatalf("item size = %d, want 2048", payload.Media[1].FileSizeBytes)
	}
}

func TestDownloadBlockedBySecurityPolicy(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), nil, downloadStub{}, nil, nil, RouterOptions{Security: SecurityOptions{Guard: guardStub{err: errors.New("blocked")}}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", bytes.NewBufferString(`{"url":"https://blocked.example.com/file.mp4","platform":"twitter"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestDownloadEndpointCanAutoEscalateToAsyncJob(t *testing.T) {
	artifactStore, err := storage.NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	jobManager, err := storage.NewJobManager(filepath.Join(t.TempDir(), "jobs"), artifactStore, 30*time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), audioExtractStub{}, downloadStub{}, convertStub{}, mergeStub{}, RouterOptions{Jobs: jobManager, ArtifactStore: artifactStore})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", bytes.NewBufferString(`{"url":"https://soundcloud.com/demo/track","audio_only":true,"format":"m4a","async":true}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	var payload struct {
		Data struct {
			Mode string `json:"mode"`
			Job  struct {
				ID string `json:"id"`
			} `json:"job"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Data.Mode != "async" || payload.Data.Job.ID == "" {
		t.Fatalf("payload = %#v", payload)
	}
	waitForJobCompletion(t, router, payload.Data.Job.ID)
}

func TestDownloadEndpointCanUsePreferRespondAsync(t *testing.T) {
	artifactStore, err := storage.NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	jobManager, err := storage.NewJobManager(filepath.Join(t.TempDir(), "jobs"), artifactStore, 30*time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), audioExtractStub{}, downloadStub{}, convertStub{}, mergeStub{}, RouterOptions{Jobs: jobManager, ArtifactStore: artifactStore})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", bytes.NewBufferString(`{"url":"https://soundcloud.com/demo/track","audio_only":true,"format":"m4a"}`))
	req.Header.Set("Prefer", "respond-async")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	var payload struct {
		Data struct {
			Job struct {
				ID string `json:"id"`
			} `json:"job"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Data.Job.ID == "" {
		t.Fatal("expected async job id")
	}
	waitForJobCompletion(t, router, payload.Data.Job.ID)
}

func TestAsyncJobLifecycle(t *testing.T) {
	artifactStore, err := storage.NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	jobManager, err := storage.NewJobManager(filepath.Join(t.TempDir(), "jobs"), artifactStore, 30*time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), nil, downloadStub{}, nil, nil, RouterOptions{Jobs: jobManager, ArtifactStore: artifactStore})
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/jobs", bytes.NewBufferString(`{"type":"download","url":"https://example.com/file.bin"}`))
	createRec := httptest.NewRecorder()
	router.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusAccepted {
		t.Fatalf("create status = %d, want 202", createRec.Code)
	}
	var createPayload struct {
		Success bool `json:"success"`
		Data    struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &createPayload); err != nil {
		t.Fatal(err)
	}
	if createPayload.Data.ID == "" {
		t.Fatal("expected job id")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		statusReq := httptest.NewRequest(http.MethodGet, "/api/v1/jobs/"+createPayload.Data.ID, nil)
		statusRec := httptest.NewRecorder()
		router.ServeHTTP(statusRec, statusReq)
		if statusRec.Code != http.StatusOK {
			t.Fatalf("status code = %d, body = %q", statusRec.Code, statusRec.Body.String())
		}
		var statusPayload struct {
			Success bool `json:"success"`
			Data    struct {
				State    string `json:"state"`
				Artifact *struct {
					ID string `json:"id"`
				} `json:"artifact"`
			} `json:"data"`
		}
		if err := json.Unmarshal(statusRec.Body.Bytes(), &statusPayload); err != nil {
			t.Fatal(err)
		}
		if statusPayload.Data.State == storage.StateCompleted && statusPayload.Data.Artifact != nil {
			artifactReq := httptest.NewRequest(http.MethodGet, "/api/v1/jobs/"+createPayload.Data.ID+"/artifact", nil)
			artifactRec := httptest.NewRecorder()
			router.ServeHTTP(artifactRec, artifactReq)
			if artifactRec.Code != http.StatusOK {
				t.Fatalf("artifact status = %d, want 200", artifactRec.Code)
			}
			if artifactRec.Body.String() != "demo" {
				t.Fatalf("artifact body = %q, want demo", artifactRec.Body.String())
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job did not complete in time")
}

func waitForJobCompletion(t *testing.T, router http.Handler, jobID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/jobs/"+jobID, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var payload struct {
			Data struct {
				State string `json:"state"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err == nil && (payload.Data.State == storage.StateCompleted || payload.Data.State == storage.StateFailed) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish before timeout", jobID)
}

func TestCookieHostPolicy(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), extractStub{}, nil, nil, nil, RouterOptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(`{"url":"file:///tmp/demo","auth":{"cookie":"sid=1"}}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Error.Code != "cookie_host_invalid" {
		t.Fatalf("code = %q, want cookie_host_invalid", payload.Error.Code)
	}
}

func TestCookiePolicyAllowsValidHost(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), extractStub{}, nil, nil, nil, RouterOptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(`{"url":"https://example.com/post","auth":{"cookie":"sid=1"}}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestCookiePolicyRejectsExplicitPairHostlessURL(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), extractStub{}, nil, nil, mergeStub{}, RouterOptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/merge", bytes.NewBufferString(`{"video_url":"https://cdn.example.com/video.mp4","audio_url":"file:///tmp/audio.m4a","format":"mp4","auth":{"cookie":"sid=1"}}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestDownloadRejectsAmbiguousURLAndPairRequest(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), extractStub{}, downloadStub{}, convertStub{}, mergeStub{}, RouterOptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", bytes.NewBufferString(`{"url":"https://example.com/post","video_url":"https://cdn.example.com/video.mp4","audio_url":"https://cdn.example.com/audio.m4a"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestMergeCookieHeaderUsesExplicitPairHosts(t *testing.T) {
	request := MediaRequest{VideoURL: "https://cdn.example.com/video.mp4", AudioURL: "https://cdn.example.com/audio.m4a"}
	request.Auth.Cookie = "sid=1"
	if got := mergeCookieHeader(request); got != "sid=1" {
		t.Fatalf("cookie = %q, want sid=1", got)
	}

	request.AudioURL = "https://other.example.com/audio.m4a"
	if got := mergeCookieHeader(request); got != "" {
		t.Fatalf("cookie = %q, want empty for cross-host explicit pair", got)
	}
}

func TestJobRejectsAmbiguousURLAndPairRequest(t *testing.T) {
	artifactStore, err := storage.NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	jobManager, err := storage.NewJobManager(filepath.Join(t.TempDir(), "jobs"), artifactStore, 30*time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), extractStub{}, downloadStub{}, convertStub{}, mergeStub{}, RouterOptions{Jobs: jobManager, ArtifactStore: artifactStore})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/jobs", bytes.NewBufferString(`{"type":"download","url":"https://example.com/post","video_url":"https://cdn.example.com/video.mp4","audio_url":"https://cdn.example.com/audio.m4a"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestAsyncDownloadJobUsesSmartDownloadModeMetadata(t *testing.T) {
	artifactStore, err := storage.NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	jobManager, err := storage.NewJobManager(filepath.Join(t.TempDir(), "jobs"), artifactStore, 30*time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), audioExtractStub{}, downloadStub{}, convertStub{}, mergeStub{}, RouterOptions{Jobs: jobManager, ArtifactStore: artifactStore})
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/jobs", bytes.NewBufferString(`{"type":"download","url":"https://soundcloud.com/demo/track","audio_only":true,"format":"mp3"}`))
	createRec := httptest.NewRecorder()
	router.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusAccepted {
		t.Fatalf("create status = %d, want 202", createRec.Code)
	}
	var createPayload struct {
		Data struct {
			ID          string `json:"id"`
			StatusURL   string `json:"status_url"`
			ArtifactURL string `json:"artifact_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &createPayload); err != nil {
		t.Fatal(err)
	}
	if createPayload.Data.StatusURL != "/api/v1/jobs/"+createPayload.Data.ID {
		t.Fatalf("status_url = %q", createPayload.Data.StatusURL)
	}
	if createPayload.Data.ArtifactURL != "/api/v1/jobs/"+createPayload.Data.ID+"/artifact" {
		t.Fatalf("artifact_url = %q", createPayload.Data.ArtifactURL)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		statusReq := httptest.NewRequest(http.MethodGet, "/api/v1/jobs/"+createPayload.Data.ID, nil)
		statusRec := httptest.NewRecorder()
		router.ServeHTTP(statusRec, statusReq)
		var statusPayload struct {
			Data struct {
				State           string   `json:"state"`
				SelectedFormats []string `json:"selected_formats"`
				StatusURL       string   `json:"status_url"`
				ArtifactURL     string   `json:"artifact_url"`
			} `json:"data"`
		}
		if err := json.Unmarshal(statusRec.Body.Bytes(), &statusPayload); err != nil {
			t.Fatal(err)
		}
		if statusPayload.Data.State == storage.StateCompleted {
			if statusPayload.Data.StatusURL != "/api/v1/jobs/"+createPayload.Data.ID {
				t.Fatalf("status_url = %q", statusPayload.Data.StatusURL)
			}
			if statusPayload.Data.ArtifactURL != "/api/v1/jobs/"+createPayload.Data.ID+"/artifact" {
				t.Fatalf("artifact_url = %q", statusPayload.Data.ArtifactURL)
			}
			if len(statusPayload.Data.SelectedFormats) == 0 {
				t.Fatal("expected selected_formats summary for async smart download")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("async smart download job did not complete in time")
}

func TestDownloadEndpointUsesMergeForQualityRequests(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), extractStub{}, downloadStub{}, nil, mergeStub{}, RouterOptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", bytes.NewBufferString(`{"url":"https://example.com/post","quality":"480p","format":"mp4"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Fetchmoona-Mode") != "progressive" {
		t.Fatalf("mode header = %q", rec.Header().Get("X-Fetchmoona-Mode"))
	}
}

func TestDownloadEndpointUsesConvertForAudioOnly(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), extractStub{}, downloadStub{}, convertStub{}, mergeStub{}, RouterOptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", bytes.NewBufferString(`{"url":"https://cdn.example.com/video.mp4","audio_only":true,"format":"mp3"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Fetchmoona-Mode") != "convert" {
		t.Fatalf("mode header = %q", rec.Header().Get("X-Fetchmoona-Mode"))
	}
}

func TestDownloadEndpointUsesExtractedAudioSourceForAudioPages(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), audioExtractStub{}, downloadStub{}, convertStub{}, mergeStub{}, RouterOptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", bytes.NewBufferString(`{"url":"https://soundcloud.com/demo/track","audio_only":true,"format":"mp3"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Fetchmoona-Mode") != "audio_direct" {
		t.Fatalf("mode header = %q", rec.Header().Get("X-Fetchmoona-Mode"))
	}
}

func TestDownloadEndpointUsesConvertForHLSAudioSource(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), hlsAudioExtractStub{}, downloadStub{}, convertStub{}, mergeStub{}, RouterOptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", bytes.NewBufferString(`{"url":"https://soundcloud.com/demo/track","audio_only":true,"format":"m4a"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Fetchmoona-Mode") != "audio_convert" {
		t.Fatalf("mode header = %q", rec.Header().Get("X-Fetchmoona-Mode"))
	}
}

func TestCookieForDirectSourceStripsCrossHostCookie(t *testing.T) {
	if got := netutil.CookieForSameHost("sid=1", "https://soundcloud.com/demo/track", "https://cdn.example.com/audio.mp3"); got != "" {
		t.Fatalf("CookieForSameHost() = %q", got)
	}
}

func TestEnvelopeShapeOnSuccess(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), extractStub{}, nil, nil, nil, RouterOptions{Health: HealthOptions{}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(`{"url":"https://example.com"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	for _, field := range []string{"success", "response_time_ms", "data"} {
		if _, ok := raw[field]; !ok {
			t.Fatalf("missing required field %q in success envelope", field)
		}
	}
	if _, ok := raw["error"]; ok {
		t.Fatal("success envelope should not contain error field")
	}
}

func TestEnvelopeShapeOnError(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), nil, nil, nil, nil, RouterOptions{Health: HealthOptions{}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(`{"url":"https://example.com"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	for _, field := range []string{"success", "response_time_ms", "error"} {
		if _, ok := raw[field]; !ok {
			t.Fatalf("missing required field %q in error envelope", field)
		}
	}
	var errObj struct {
		Kind    string `json:"kind"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw["error"], &errObj); err != nil {
		t.Fatalf("json.Unmarshal(error) = %v", err)
	}
	if errObj.Kind == "" || errObj.Code == "" || errObj.Message == "" {
		t.Fatalf("error envelope missing kind/code/message: %+v", errObj)
	}
}

func TestStableErrorCodes(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil))
	nilRouter := NewRouter(logger, nil, nil, nil, nil, RouterOptions{Health: HealthOptions{}})
	withExtract := NewRouter(logger, extractStub{}, nil, nil, nil, RouterOptions{Health: HealthOptions{}})
	tests := []struct {
		name     string
		router   http.Handler
		method   string
		path     string
		body     string
		wantCode string
		wantHTTP int
	}{
		{"extract_service_unavailable", nilRouter, http.MethodPost, "/api/v1/extract", `{"url":"https://example.com"}`, "extract_service_unavailable", 500},
		{"invalid_request_body", withExtract, http.MethodPost, "/api/v1/extract", `{bad json`, "invalid_request_body", 400},
		{"extract_url_required", withExtract, http.MethodPost, "/api/v1/extract", `{"url":""}`, "extract_url_required", 400},
		{"cookie_too_large", withExtract, http.MethodPost, "/api/v1/extract", `{"url":"https://example.com","auth":{"cookie":"` + strings.Repeat("a", 16385) + `"}}`, "cookie_too_large", 400},
		{"download_service_unavailable", nilRouter, http.MethodPost, "/api/v1/download", `{"url":"https://cdn.example.com/file.mp4"}`, "download_service_unavailable", 500},
		{"job_service_unavailable", nilRouter, http.MethodPost, "/api/v1/jobs", `{"type":"download","url":"https://example.com/file.mp4"}`, "job_service_unavailable", 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, bytes.NewBufferString(tt.body))
			rec := httptest.NewRecorder()
			tt.router.ServeHTTP(rec, req)
			if rec.Code != tt.wantHTTP {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantHTTP)
			}
			var payload struct {
				Success bool `json:"success"`
				Error   struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("json.Unmarshal() error = %v", err)
			}
			if payload.Success {
				t.Fatal("expected unsuccessful response")
			}
			if payload.Error.Code != tt.wantCode {
				t.Fatalf("error code = %q, want %q", payload.Error.Code, tt.wantCode)
			}
		})
	}
}

func TestHealthEndpointEnvelopeShape(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), nil, nil, nil, nil, RouterOptions{Health: HealthOptions{}})
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	for _, field := range []string{"success", "response_time_ms", "data"} {
		if _, ok := raw[field]; !ok {
			t.Fatalf("missing required field %q", field)
		}
	}
}

func TestHealthEndpointRendersHTMLForBrowserAccept(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), nil, nil, nil, nil, RouterOptions{Health: HealthOptions{}})
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(strings.ToLower(rec.Header().Get("Content-Type")), "text/html") {
		t.Fatalf("content-type = %q, want text/html", rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "Fetchmoona Health") {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestHealthEndpointJSONWhenFormatQueryForcesJSON(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), nil, nil, nil, nil, RouterOptions{Health: HealthOptions{}})
	req := httptest.NewRequest(http.MethodGet, "/health?format=json", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(strings.ToLower(rec.Header().Get("Content-Type")), "application/json") {
		t.Fatalf("content-type = %q, want application/json", rec.Header().Get("Content-Type"))
	}
}

func TestStatsEndpointEnvelopeShape(t *testing.T) {
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), nil, nil, nil, nil, RouterOptions{Health: HealthOptions{}})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/stats", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var payload struct {
		Success        bool          `json:"success"`
		ResponseTimeMS int64         `json:"response_time_ms"`
		Data           statsResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if !payload.Success {
		t.Fatal("expected success response")
	}
}

func TestMirrorWorkerBlockedErrorCode(t *testing.T) {
	mirrorErr := errors.New("blocked mirror worker host")
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), extractStub{}, nil, nil, nil, RouterOptions{Security: SecurityOptions{Guard: guardStub{err: mirrorErr}}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(`{"url":"https://mirror.workers.dev/video"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Error.Code != "blocked_mirror_worker" {
		t.Fatalf("code = %q, want blocked_mirror_worker", payload.Error.Code)
	}
}

func TestOversizedCookieRejected(t *testing.T) {
	cookie := strings.Repeat("a", 16385)
	body := `{"url":"https://example.com/post","auth":{"cookie":"` + cookie + `"}}`
	router := NewRouter(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), extractStub{}, nil, nil, nil, RouterOptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestFilterAndMapMediaIncludesZeroByteSources(t *testing.T) {
	items := []extract.MediaItem{
		{
			Index:    0,
			Type:     "video",
			Filename: "sample.mp4",
			Sources: []extract.MediaSource{
				{
					URL:           "https://cdn.example.com/hls.m3u8",
					FileSizeBytes: 0,
					StreamProfile: extract.StreamProfileVideoOnlyAdaptive,
					HasVideo:      true,
				},
				{
					URL:           "https://cdn.example.com/invalid",
					FileSizeBytes: -1,
				},
				{
					URL:           "https://cdn.example.com/file.mp4",
					FileSizeBytes: 1024,
					StreamProfile: extract.StreamProfileMuxedProg,
					HasVideo:      true,
					HasAudio:      true,
				},
			},
		},
	}

	got := filterAndMapMedia(items)
	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1", len(got))
	}
	if len(got[0].Sources) != 2 {
		t.Fatalf("len(got[0].Sources) = %d, want 2", len(got[0].Sources))
	}

	var hasZeroSource bool
	for _, src := range got[0].Sources {
		if src.URL == "https://cdn.example.com/hls.m3u8" {
			hasZeroSource = true
			if src.FileSizeBytes != 0 {
				t.Fatalf("zero-byte source size = %d, want 0", src.FileSizeBytes)
			}
		}
		if src.URL == "https://cdn.example.com/invalid" {
			t.Fatal("negative-size source should have been filtered out")
		}
	}
	if !hasZeroSource {
		t.Fatal("expected zero-byte source to be included")
	}
}
