package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"fetchmoona/internal/api/middleware"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/requestctx"
	"fetchmoona/internal/storage"
	"fetchmoona/internal/usage"
	"github.com/jackc/pgx/v5/pgxpool"
)

type stubExtractService struct{ result *extract.Result }

type stubAvailabilityService struct {
	blockedPlatforms map[string]bool
}

type recordingUsageService struct {
	events   []usage.Event
	required bool
}

func (s *recordingUsageService) Close() {}

func (s *recordingUsageService) Enabled() bool { return true }

func (s *recordingUsageService) Pool() *pgxpool.Pool { return nil }

func (s *recordingUsageService) ValidateAPIKey(ctx context.Context, rawKey string) (string, string, error) {
	return "", "", nil
}

func (s *recordingUsageService) APIKeyRequired(ctx context.Context) bool { return s.required }

func (s *recordingUsageService) RecordUsage(ctx context.Context, event usage.Event) error {
	s.events = append(s.events, event)
	return nil
}

func (s *recordingUsageService) RateLimitRules(ctx context.Context) ([]usage.RateLimitRule, error) {
	return nil, nil
}

func (s *recordingUsageService) ResolveRateLimitRole(ctx context.Context, actorType, userID, apiKeyID string) (string, error) {
	return "public", nil
}

func (s stubExtractService) Extract(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error) {
	return s.result, nil
}

func (s stubAvailabilityService) Current(ctx context.Context) usage.AvailState {
	return usage.AvailState{}
}

func (s stubAvailabilityService) IsBlocked(ctx context.Context, service usage.ServiceKind) bool {
	return false
}

func (s stubAvailabilityService) IsPlatformBlocked(ctx context.Context, platform string) bool {
	return s.blockedPlatforms[strings.TrimSpace(strings.ToLower(platform))]
}

func TestExtractRouteSuccessEnvelope(t *testing.T) {
	for _, path := range []string{"/api/v1/extract"} {
		t.Run(path, func(t *testing.T) {
			svc := stubExtractService{result: &extract.Result{SourceURL: "https://example.com/post", Platform: "x", ContentType: "video", Media: []extract.MediaItem{{Type: "video", Sources: []extract.MediaSource{{URL: "https://cdn.example.com/a.mp4", FileSizeBytes: 1, HasVideo: true, HasAudio: true, IsProgressive: true}}}}}}
			r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"url":"https://example.com/post"}`))
			w := httptest.NewRecorder()
			NewMux(nil, svc, nil, nil, nil, RouterOptions{}).ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d", w.Code)
			}
			var payload map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if payload["success"] != true || payload["data"] == nil {
				t.Fatalf("bad envelope: %#v", payload)
			}
		})
	}
}

func TestExtractRouteRecordsUsageEvent(t *testing.T) {
	usageSvc := &recordingUsageService{}
	svc := stubExtractService{result: &extract.Result{SourceURL: "https://example.com/post", Platform: "twitter", ContentType: "video", Media: []extract.MediaItem{{Type: "video", Sources: []extract.MediaSource{{URL: "https://cdn.example.com/a.mp4", FileSizeBytes: 1, HasVideo: true, HasAudio: true, IsProgressive: true}}}}}}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/extract", strings.NewReader(`{"url":"https://example.com/post","auth":{"cookie":"session=1"}}`))
	r = r.WithContext(requestctx.WithStartedAt(r.Context(), time.Now().Add(-25*time.Millisecond)))
	w := httptest.NewRecorder()

	NewMux(nil, svc, nil, nil, nil, RouterOptions{Usage: usageSvc}).ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if len(usageSvc.events) != 1 {
		t.Fatalf("usage events = %d, want 1", len(usageSvc.events))
	}
	event := usageSvc.events[0]
	if event.Action != "api_extract" {
		t.Fatalf("action = %q, want %q", event.Action, "api_extract")
	}
	if event.Channel != middleware.ChannelAPI {
		t.Fatalf("channel = %q, want %q", event.Channel, middleware.ChannelAPI)
	}
	if event.ActorType != middleware.ActorAnonymous {
		t.Fatalf("actor_type = %q, want %q", event.ActorType, middleware.ActorAnonymous)
	}
	if event.PlatformRequested != "" {
		t.Fatalf("platform_requested = %q, want empty", event.PlatformRequested)
	}
	if event.PlatformResolved != "twitter" {
		t.Fatalf("platform_resolved = %q, want %q", event.PlatformResolved, "twitter")
	}
	if event.BytesOut != 0 {
		t.Fatalf("bytes_out = %d, want 0 for API channel", event.BytesOut)
	}
	if !event.CookieUsed {
		t.Fatal("expected CookieUsed=true")
	}
	if event.HTTPStatus != http.StatusOK {
		t.Fatalf("status = %d, want %d", event.HTTPStatus, http.StatusOK)
	}
	if !event.Success {
		t.Fatal("expected Success=true")
	}
}

func TestExtractRouteRequiresAPIKeyWhenSecurityMiddlewareEnablesIt(t *testing.T) {
	usageSvc := &recordingUsageService{required: true}
	svc := stubExtractService{result: &extract.Result{SourceURL: "https://example.com/post", Platform: "twitter", ContentType: "video", Media: []extract.MediaItem{{Type: "video", Sources: []extract.MediaSource{{URL: "https://cdn.example.com/a.mp4", FileSizeBytes: 1, HasVideo: true, HasAudio: true, IsProgressive: true}}}}}}
	handler := middleware.RouteSecurity(middleware.RouteSecurityOptions{
		APIKeyRequirement: usageSvc,
		APIKeyValidator:   usageSvc,
	})(NewMux(nil, svc, nil, nil, nil, RouterOptions{Usage: usageSvc}))
	r := httptest.NewRequest(http.MethodPost, "/api/v1/extract", strings.NewReader(`{"url":"https://example.com/post"}`))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, r)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusUnauthorized)
	}
	var payload struct {
		Success bool `json:"success"`
		Error   struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Success || payload.Error.Code != "auth_missing_api_key" {
		t.Fatalf("bad error payload: %#v", payload)
	}
	if len(usageSvc.events) != 0 {
		t.Fatalf("usage events = %d, want 0", len(usageSvc.events))
	}
}

func TestExtractRouteMissingServiceErrorEnvelope(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/extract", strings.NewReader(`{"url":"https://example.com/post"}`))
	w := httptest.NewRecorder()
	NewMux(nil, nil, nil, nil, nil, RouterOptions{}).ServeHTTP(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", w.Code)
	}
	var payload struct {
		Success bool `json:"success"`
		Error   struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Success || payload.Error.Code != "extract_service_unavailable" {
		t.Fatalf("bad error payload: %#v", payload)
	}
}

func TestWebExtractRouteBlocksDisabledPlatformByPolicy(t *testing.T) {
	svc := stubExtractService{result: &extract.Result{
		SourceURL:   "https://www.facebook.com/share/p/123",
		Platform:    "facebook",
		ContentType: "video",
		Media: []extract.MediaItem{{
			Type: "video",
			Sources: []extract.MediaSource{{
				URL:           "https://cdn.example.com/a.mp4",
				FileSizeBytes: 1,
				HasVideo:      true,
				HasAudio:      true,
				IsProgressive: true,
			}},
		}},
	}}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/web/extract", strings.NewReader(`{"url":"https://www.facebook.com/share/p/123"}`))
	w := httptest.NewRecorder()

	NewMux(nil, svc, nil, nil, nil, RouterOptions{
		Availability: stubAvailabilityService{blockedPlatforms: map[string]bool{"facebook": true}},
	}).ServeHTTP(w, r)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var payload struct {
		Success bool `json:"success"`
		Error   struct {
			Code string `json:"code"`
			Kind string `json:"kind"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Success || payload.Error.Code != "platform_disabled" || payload.Error.Kind != "maintenance" {
		t.Fatalf("bad error payload: %#v", payload)
	}
}

func TestAPIExtractRouteIgnoresWebPlatformPolicy(t *testing.T) {
	svc := stubExtractService{result: &extract.Result{
		SourceURL:   "https://www.facebook.com/share/p/123",
		Platform:    "facebook",
		ContentType: "video",
		Media: []extract.MediaItem{{
			Type: "video",
			Sources: []extract.MediaSource{{
				URL:           "https://cdn.example.com/a.mp4",
				FileSizeBytes: 1,
				HasVideo:      true,
				HasAudio:      true,
				IsProgressive: true,
			}},
		}},
	}}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/extract", strings.NewReader(`{"url":"https://www.facebook.com/share/p/123"}`))
	w := httptest.NewRecorder()

	NewMux(nil, svc, nil, nil, nil, RouterOptions{
		Availability: stubAvailabilityService{blockedPlatforms: map[string]bool{"facebook": true}},
	}).ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
}

func TestCancelJobRouteCancelsPendingJob(t *testing.T) {
	artifacts, err := storage.NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := storage.NewJobManager(filepath.Join(t.TempDir(), "jobs"), artifacts, time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Close()

	started := make(chan struct{})
	job, err := jobs.Create(context.Background(), "download", storage.PriorityFree, func(ctx context.Context, update func(storage.JobUpdate)) (*storage.Artifact, storage.JobMetadata, *storage.JobError) {
		close(started)
		<-ctx.Done()
		return nil, storage.JobMetadata{}, &storage.JobError{Code: "cancelled", Message: ctx.Err().Error()}
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	r := httptest.NewRequest(http.MethodDelete, "/api/v1/jobs/"+job.ID, nil)
	w := httptest.NewRecorder()
	NewMux(nil, nil, nil, nil, nil, RouterOptions{Jobs: jobs}).ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	got := waitAPIJobState(t, jobs, job.ID, storage.StateCancelled)
	if got.State != storage.StateCancelled {
		t.Fatalf("state = %s", got.State)
	}
}

func TestWebJobRouteReturnsWebURLs(t *testing.T) {
	artifacts, err := storage.NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := storage.NewJobManager(filepath.Join(t.TempDir(), "jobs"), artifacts, time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Close()
	job, err := jobs.Create(context.Background(), "download", storage.PriorityFree, func(ctx context.Context, update func(storage.JobUpdate)) (*storage.Artifact, storage.JobMetadata, *storage.JobError) {
		return nil, storage.JobMetadata{}, &storage.JobError{Code: "boom", Message: "failed"}
	})
	if err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRequest(http.MethodGet, "/api/v1/jobs/"+job.ID, nil)
	w := httptest.NewRecorder()
	NewMux(nil, nil, nil, nil, nil, RouterOptions{Jobs: jobs}).ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var payload struct {
		Data struct {
			StatusURL   string `json:"status_url"`
			ArtifactURL string `json:"artifact_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Data.StatusURL != "/api/v1/jobs/"+job.ID || payload.Data.ArtifactURL != "/api/v1/jobs/"+job.ID+"/artifact" {
		t.Fatalf("bad urls: %#v", payload.Data)
	}
}

func waitAPIJobState(t *testing.T, jobs *storage.JobManager, id, state string) *storage.Job {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		job, err := jobs.Get(id)
		if err == nil && job.State == state {
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %s did not reach %s", id, state)
	return nil
}

func TestHealthzEndpoints(t *testing.T) {
	mux := NewMux(nil, nil, nil, nil, nil, RouterOptions{ReadyFn: func() bool { return false }})

	liveReq := httptest.NewRequest(http.MethodGet, "/healthz/live", nil)
	liveRec := httptest.NewRecorder()
	mux.ServeHTTP(liveRec, liveReq)
	if liveRec.Code != http.StatusOK {
		t.Fatalf("live status = %d", liveRec.Code)
	}

	readyReq := httptest.NewRequest(http.MethodGet, "/healthz/ready", nil)
	readyRec := httptest.NewRecorder()
	mux.ServeHTTP(readyRec, readyReq)
	if readyRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("ready status = %d", readyRec.Code)
	}

	mux = NewMux(nil, nil, nil, nil, nil, RouterOptions{ReadyFn: func() bool { return true }})
	readyRec = httptest.NewRecorder()
	mux.ServeHTTP(readyRec, readyReq)
	if readyRec.Code != http.StatusOK {
		t.Fatalf("ready status after ready = %d", readyRec.Code)
	}

	htmlReq := httptest.NewRequest(http.MethodGet, "/health", nil)
	htmlReq.Header.Set("Accept", "text/html")
	htmlRec := httptest.NewRecorder()
	mux.ServeHTTP(htmlRec, htmlReq)
	if htmlRec.Code != http.StatusOK {
		t.Fatalf("html status = %d", htmlRec.Code)
	}
	if !strings.Contains(htmlRec.Body.String(), "<!DOCTYPE html>") {
		t.Fatalf("expected html response, got: %s", htmlRec.Body.String())
	}

	jsonReq := httptest.NewRequest(http.MethodGet, "/health", nil)
	jsonRec := httptest.NewRecorder()
	mux.ServeHTTP(jsonRec, jsonReq)
	if jsonRec.Code != http.StatusOK {
		t.Fatalf("json health status = %d", jsonRec.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(jsonRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("expected json response, got: %s", jsonRec.Body.String())
	}
	if payload["success"] != true {
		t.Fatalf("bad json response: %v", payload)
	}
}

func TestMediaRoutesAreRateLimited(t *testing.T) {
	limiter := middleware.NewRateLimiter(1, 1)
	mux := NewMux(nil, nil, nil, nil, nil, RouterOptions{MediaLimiter: limiter})

	for i, want := range []int{http.StatusInternalServerError, http.StatusTooManyRequests} {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/download", strings.NewReader(`{"url":"https://example.com/a.mp4"}`))
		r.RemoteAddr = "203.0.113.10:1234"
		w := httptest.NewRecorder()

		mux.ServeHTTP(w, r)

		if w.Code != want {
			t.Fatalf("request %d status = %d, want %d", i+1, w.Code, want)
		}
	}
}

func TestAllRoutesAreRateLimitedByCategory(t *testing.T) {
	mediaLimiter := middleware.NewRateLimiter(1, 1)
	jobLimiter := middleware.NewRateLimiter(1, 1)
	mux := NewMux(nil, nil, nil, nil, nil, RouterOptions{
		MediaLimiter: mediaLimiter,
		JobLimiter:   jobLimiter,
	})
	addrCounter := 10

	checkLimited := func(method, path, body string, wantFirst int) {
		t.Helper()
		addrCounter++
		remoteAddr := "203.0.113." + strconv.Itoa(addrCounter) + ":1234"
		for i, want := range []int{wantFirst, http.StatusTooManyRequests} {
			r := httptest.NewRequest(method, path, strings.NewReader(body))
			r.RemoteAddr = remoteAddr
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != want {
				t.Fatalf("%s %s request %d status = %d, want %d", method, path, i+1, w.Code, want)
			}
		}
	}

	checkLimited(http.MethodPost, "/api/v1/extract", `{"url":"https://example.com/post"}`, http.StatusInternalServerError)
	checkLimited(http.MethodGet, "/api/v1/proxy?url=https%3A%2F%2Fexample.com%2Fa.mp4", "", http.StatusInternalServerError)
	checkLimited(http.MethodPost, "/api/v1/download", `{"url":"https://example.com/a.mp4"}`, http.StatusInternalServerError)
	checkLimited(http.MethodPost, "/api/v1/convert", `{"url":"https://example.com/a.mp4"}`, http.StatusInternalServerError)
	checkLimited(http.MethodPost, "/api/v1/merge", `{"url":"https://example.com/a.mp4","video_url":"https://example.com/v.mp4","audio_url":"https://example.com/a.m4a"}`, http.StatusInternalServerError)
	checkLimited(http.MethodGet, "/health", "", http.StatusOK)
	checkLimited(http.MethodGet, "/healthz/live", "", http.StatusOK)
	checkLimited(http.MethodGet, "/healthz/ready", "", http.StatusOK)
	checkLimited(http.MethodPost, "/api/v1/jobs", `{"type":"download","url":"https://example.com/a.mp4"}`, http.StatusInternalServerError)
	checkLimited(http.MethodGet, "/api/v1/jobs/job_123", "", http.StatusInternalServerError)
	checkLimited(http.MethodDelete, "/api/v1/jobs/job_123", "", http.StatusInternalServerError)
	checkLimited(http.MethodGet, "/api/v1/jobs/job_123/artifact", "", http.StatusInternalServerError)
	checkLimited(http.MethodGet, "/api/v1/stats", "", http.StatusOK)
	checkLimited(http.MethodPost, "/api/v1/stats/log", `{"kind":"test"}`, http.StatusBadRequest)
}

func TestUsageMetadataPreservesBodyForMainDecoder(t *testing.T) {
	body := `{"url":"https://example.com/file.mp4","platform":"youtube","auth":{"cookie":"session=abc"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", strings.NewReader(body))

	if got := platformFromBody(req); got != "youtube" {
		t.Fatalf("platform = %q, want %q", got, "youtube")
	}
	if got := firstCookieHeader(req); got != "session=abc" {
		t.Fatalf("cookie = %q, want %q", got, "session=abc")
	}

	decoded, err := decodeMediaRequest(req)
	if err != nil {
		t.Fatalf("decodeMediaRequest() error = %v", err)
	}
	if decoded.URL != "https://example.com/file.mp4" {
		t.Fatalf("decoded URL = %q", decoded.URL)
	}
	if decoded.Platform != "youtube" {
		t.Fatalf("decoded platform = %q", decoded.Platform)
	}
	if decoded.Auth.Cookie != "session=abc" {
		t.Fatalf("decoded cookie = %q", decoded.Auth.Cookie)
	}
}
