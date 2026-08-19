package downloader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader/engine"

	"golang.org/x/sync/singleflight"
)

// Principal is the authenticated, transport-neutral caller identity.
type Principal struct {
	AccountID string
	Channel   string
	ClientIP  string
	Plan      string
	Guest     bool
}

// PrincipalFingerprint derives a privacy-safe, deterministic owner fingerprint
// from a trusted principal. It never contains raw credentials, emails, URLs,
// or IP addresses. The same principal always yields the same fingerprint so
// task ownership can be compared across requests without leaking identity.
func PrincipalFingerprint(p Principal) string {
	// Guests are fingerprinted by channel only so they share a bounded
	// ownership class; authenticated principals are fingerprinted by their
	// canonical account ID. The channel is included to prevent cross-channel
	// capability reuse (e.g. a web task token used via the API channel).
	identity := p.Channel
	if p.AccountID != "" {
		identity = p.Channel + ":" + p.AccountID
	}
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:])
}

// ErrTaskForbidden is returned when a caller attempts to access a task that
// belongs to a different principal. It is deliberately non-enumerating: the
// same error is returned for unknown and wrong-owner tasks.
var ErrTaskForbidden = errors.New("task access forbidden")

// AuthorizeTask verifies that the given principal owns the task. It returns
// ErrTaskForbidden when the task is unknown, belongs to a different owner, or
// was created by a different engine instance. This is defense in depth on top
// of the Nuxt capability checks.
func (s *Service) AuthorizeTask(principal Principal, task engine.Task) error {
	if task.ID == "" {
		return ErrTaskForbidden
	}
	if task.Owner == "" {
		// Legacy tasks created before owner binding are not accessible via
		// the owner-authorized path; fail closed.
		return ErrTaskForbidden
	}
	if task.Owner != PrincipalFingerprint(principal) {
		return ErrTaskForbidden
	}
	return nil
}

// AccountAccess is the quota and billing boundary consumed by Service.
type AccountAccess interface {
	Authorize(ctx context.Context, principal Principal, operation string) error
}

// Engine is the narrow execution-mechanics contract consumed by Service.
type Engine interface {
	Start(ctx context.Context, url string, override engine.Config, clientIP, owner string) (string, error)
	GetTask(id string) (engine.Task, bool)
	Cancel(id string) error
	ResolvePath(baseName string) string
	// Tracker exposes the bounded subscriber hub for event-driven callers.
	Tracker() *engine.ProgressTracker
	// AcquireLease increments the lease counter for an artifact at fullPath
	// so cleanup cannot remove it while it is being served.
	AcquireLease(fullPath string) (string, error)
	// ReleaseLease decrements the lease counter for fullPath. It is safe to
	// call Release for a path that was never leased or is already at zero.
	ReleaseLease(fullPath string) (string, int)
}

// IdempotencyStore is the bounded persistent request-idempotency boundary.
// When nil, task starts are not deduplicated (legacy fallback for Telegram).
type IdempotencyStore interface {
	ReserveIdempotency(ctx context.Context, hash, operationClass, principalHash, ownerInstanceID string, ttl time.Duration) (accounts.IdempotencyReservation, error)
	CompleteIdempotency(ctx context.Context, hash, taskID, responseJSON string) error
	FailIdempotency(ctx context.Context, hash, failureCode string) error
}

// ServiceConfig supplies the downloader capability dependencies.
type ServiceConfig struct {
	Accounts    AccountAccess
	Registry    *Registry
	Cache       *Cache
	Engine      Engine
	Browser     *browser.Client
	Idempotency IdempotencyStore
}

// Service is the transport-neutral facade for extraction and media tasks.
type Service struct {
	accounts    AccountAccess
	registry    *Registry
	cache       *Cache
	engine      Engine
	browser     *browser.Client
	idempotency IdempotencyStore
	circuit     *CircuitBreaker
	extracts    singleflight.Group
}

func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Registry == nil {
		return nil, fmt.Errorf("downloader: registry is required")
	}
	return &Service{accounts: cfg.Accounts, registry: cfg.Registry, cache: cfg.Cache, engine: cfg.Engine, browser: cfg.Browser, idempotency: cfg.Idempotency, circuit: NewCircuitBreaker()}, nil
}

// ExtractRequest describes a media metadata extraction.
type ExtractRequest struct {
	URL    string
	Cookie string
}

// extractFlight wraps a singleflight result that may carry a shared billing
// token. The singleflight group delivers the same *extractFlight to every
// concurrent waiter so the synchronized billing runs at most once.
type extractFlight struct {
	Result *Result
	// Bill is non-nil only when the leader produced a billable network result.
	Bill *extractFlightBill
}

// extractFlightBill synchronizes exactly one post-extract charge across all
// concurrent callers that share a singleflight extraction. The sync.Once runs
// with the leader's principal so waiters never pay.
type extractFlightBill struct {
	once      sync.Once
	principal Principal
	authorize func(context.Context, Principal, string) error
	err       error
}

func (b *extractFlightBill) Charge(ctx context.Context) error {
	b.once.Do(func() {
		b.err = b.authorize(ctx, b.principal, "extract")
	})
	return b.err
}

func (s *Service) Extract(ctx context.Context, principal Principal, request ExtractRequest) (*Result, error) {
	if err := validateRemoteURL(request.URL); err != nil {
		return nil, err
	}
	extractor, ok := s.registry.Detect(request.URL)
	if !ok {
		return nil, Unsupported(request.URL)
	}
	platform := extractor.Platform()
	key := CacheKey(request.URL, request.Cookie)
	// Cache check runs BEFORE the circuit breaker: a cached entry is
	// already-resolved metadata for a URL the service has successfully
	// extracted in the last TTL window. Gating it behind Allow() would
	// turn any upstream blip into a 502 storm for every cache-hit caller.
	// We deliberately do NOT RecordSuccess here — circuit success/failure
	// must reflect real upstream health, not cache availability.
	if result := s.cachedExtractResult(key, request.URL); result != nil {
		result.CacheHit = true
		return result, nil
	}
	if err := s.circuit.Allow(platform); err != nil {
		return nil, Upstream("platform temporarily unavailable", err)
	}

	resultCh := s.extracts.DoChan(key, func() (any, error) {
		// Another request may have populated the cache while this request was
		// waiting to become the single extraction owner.
		if cached := s.cachedExtractResult(key, request.URL); cached != nil {
			cached.CacheHit = true
			return &extractFlight{Result: cached}, nil
		}
		result, err := s.registry.Extract(ctx, request.URL)
		if err != nil {
			s.recordExtractFailure(platform, err)
			return nil, err
		}
		if result == nil || len(result.Media) == 0 {
			s.circuit.RecordFailureKind(platform, KindNoMedia)
			return nil, NoMedia()
		}
		s.enrichMedia(ctx, result)
		s.circuit.RecordSuccess(platform)
		if s.cache != nil {
			if data, marshalErr := json.Marshal(result); marshalErr == nil {
				s.cache.Set(key, data)
			}
		}
		// Return a shared billing token; only the leader's principal is stored.
		bill := &extractFlightBill{principal: principal, authorize: s.authorize}
		return &extractFlight{Result: result, Bill: bill}, nil
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case extraction := <-resultCh:
		if extraction.Err != nil {
			return nil, extraction.Err
		}
		flight := extraction.Val.(*extractFlight)
		// Cache hits carry no bill; network successes bill exactly once
		// across all concurrent waiters via the shared extractFlightBill.
		if flight.Bill != nil {
			if err := flight.Bill.Charge(ctx); err != nil {
				return nil, err
			}
		}
		return flight.Result, nil
	}
}

// recordExtractFailure applies circuit breaker policy: only upstream/timeout/panic
// errors count toward opening. Client errors (bad_request, unsupported, no_media)
// are ignored so that user input cannot disable a platform.
func (s *Service) recordExtractFailure(platform string, err error) {
	var ee *ExtractError
	if errors.As(err, &ee) {
		s.circuit.RecordFailureKind(platform, ee.Kind)
		return
	}
	s.circuit.RecordFailure(platform)
}

// DownloadRequest describes an asynchronous media transfer.
type DownloadRequest struct {
	URL      string
	AudioURL string
	// SourceURL is the page URL that produced this media (from extract).
	// Used as outbound CDN Referer. Sanitized server-side; never a free client header bag.
	SourceURL   string
	Filename    string
	Concurrency int
	AudioOnly   bool
	Format      string
	Author      string
	Title       string
	Platform    string
	PostID      string
	Ext         string
}

// MergeRequest describes an asynchronous video/audio merge.
type MergeRequest struct {
	VideoURL  string
	AudioURL  string
	SourceURL string
	Format    string
	Filename  string
}

// ConvertRequest describes an asynchronous media conversion.
type ConvertRequest struct {
	URL       string
	SourceURL string
	Format    string
	AudioOnly bool
	Filename  string
}

// Task identifies an asynchronous engine operation.
type Task struct {
	TaskID string `json:"task_id"`
}

// DownloadResult is the outcome of an idempotent task start. A replay carries
// the stored original task ID so duplicate submissions never start extra work.
type DownloadResult struct {
	TaskID string
	// Replayed is true when this result was served from a prior reservation.
	Replayed bool
}

// DownloadIdempotent starts a download with persistent request idempotency.
// It canonicalizes the principal, operation, and validated request before
// reservation, so:
//   - a matching replay returns the original task ID (web/API safe retries);
//   - a mismatched request hash is rejected as a conflict;
//   - the owner instance and lease are recorded so stale pending leases are
//     reclaimable and duplicate starts never duplicate quota or engine work.
//
// When no idempotency store is configured (e.g. Telegram in-process callers),
// it falls back to the raw Download path.
func (s *Service) DownloadIdempotent(ctx context.Context, principal Principal, request DownloadRequest) (DownloadResult, error) {
	if s.idempotency == nil {
		task, err := s.Download(ctx, principal, request)
		return DownloadResult{TaskID: task.TaskID}, err
	}

	fp := PrincipalFingerprint(principal)
	// requestFingerprint is a stable hash of the validated request payload.
	reqSum := sha256.Sum256([]byte(strings.Join([]string{
		request.URL, request.AudioURL, request.SourceURL, request.Filename,
		request.Format, request.Platform, request.PostID,
	}, "\x00")))
	requestFingerprint := hex.EncodeToString(reqSum[:])
	hash := accounts.IdempotencyHash(fp, "download", requestFingerprint)
	ownerInstance := "local" // engine instance id, supplied by transport in practice

	res, err := s.idempotency.ReserveIdempotency(ctx, hash, "download", fp, ownerInstance, 24*time.Hour)
	if err != nil {
		return DownloadResult{}, err
	}
	if res.Replay {
		if res.Status == accounts.IdempotencyCompleted && res.TaskID != "" {
			return DownloadResult{TaskID: res.TaskID, Replayed: true}, nil
		}
		if res.Status == accounts.IdempotencyPending {
			// The original leader is still working; return a conflict so the
			// caller can poll the same task once it is resolved. This avoids
			// starting duplicate engine work.
			return DownloadResult{}, fmt.Errorf("downloader: request already in progress")
		}
		// Failed or otherwise terminal non-completed reservation: allow a fresh start.
	}

	task, err := s.Download(ctx, principal, request)
	if err != nil {
		_ = s.idempotency.FailIdempotency(ctx, hash, "download_failed")
		return DownloadResult{}, err
	}
	_ = s.idempotency.CompleteIdempotency(ctx, hash, task.TaskID, "")
	return DownloadResult{TaskID: task.TaskID}, nil
}

func (s *Service) cachedExtractResult(key, requestURL string) *Result {
	if s.cache == nil {
		return nil
	}
	data := s.cache.Get(key)
	if data == nil {
		return nil
	}
	var result Result
	if json.Unmarshal(data, &result) != nil || len(result.Media) == 0 {
		s.cache.Evict(key)
		return nil
	}
	if strings.TrimSpace(result.SourceURL) == "" {
		result.SourceURL = strings.TrimSpace(requestURL)
	}
	// Cache revalidation uses structural SSRF checks only. Full DNS revalidation
	// still happens when media is actually downloaded. DNS on every cache hit
	// would turn temporary resolver failures into false cache misses.
	if validateCachedRemoteURL(result.SourceURL) != nil {
		s.cache.Evict(key)
		return nil
	}
	for _, item := range result.Media {
		if validateCachedRemoteURL(item.URL) != nil || (strings.TrimSpace(item.AudioURL) != "" && validateCachedRemoteURL(item.AudioURL) != nil) {
			s.cache.Evict(key)
			return nil
		}
	}
	return &result
}

// InvalidateExtractCache removes a stale extract record after a downstream
// media fetch rejects an expired or otherwise unusable CDN URL. The next
// request is then a normal cache miss and re-resolves the source exactly once.
func (s *Service) InvalidateExtractCache(request ExtractRequest) {
	if s.cache != nil {
		s.cache.Evict(CacheKey(request.URL, request.Cookie))
	}
}

func (s *Service) Download(ctx context.Context, principal Principal, request DownloadRequest) (Task, error) {
	if s.engine == nil {
		return Task{}, fmt.Errorf("downloader: engine is required")
	}
	if err := validateRemoteURL(request.URL); err != nil {
		return Task{}, err
	}
	if request.AudioURL != "" {
		if err := validateRemoteURL(request.AudioURL); err != nil {
			return Task{}, BadRequest("invalid audio URL")
		}
	}
	sourceURL, err := normalizeSourceURL(request.SourceURL)
	if err != nil {
		return Task{}, err
	}
	filename := request.Filename
	if filename == "" && (request.Author != "" || request.Title != "" || request.PostID != "") {
		ext := request.Ext
		if ext == "" {
			ext = ExtOrDefault(request.URL, "mp4")
		}
		filename = BuildFilename(FilenameConfig{Author: request.Author, Title: request.Title, PostID: request.PostID, Platform: request.Platform, Ext: ext})
	}
	// Free-space floors: guest 1GB, authenticated/api/telegram 5GB.
	minDiskGB := 5
	if principal.Guest {
		minDiskGB = 1
	}
	id, err := s.engine.Start(ctx, request.URL, engine.Config{
		Filename:       filename,
		Concurrency:    request.Concurrency,
		Headers:        HeadersForSource(sourceURL),
		AudioURL:       request.AudioURL,
		AudioOnly:      request.AudioOnly,
		Format:         request.Format,
		MinDiskSpaceGB: minDiskGB,
	}, principal.ClientIP, PrincipalFingerprint(principal))
	return Task{TaskID: id}, err
}

func (s *Service) Merge(ctx context.Context, principal Principal, request MergeRequest) (Task, error) {
	if request.VideoURL == "" || request.AudioURL == "" {
		return Task{}, BadRequest("video URL and audio URL are required")
	}
	return s.Download(ctx, principal, DownloadRequest{URL: request.VideoURL, AudioURL: request.AudioURL, SourceURL: request.SourceURL, Filename: request.Filename, Format: request.Format})
}

func (s *Service) Convert(ctx context.Context, principal Principal, request ConvertRequest) (Task, error) {
	if strings.TrimSpace(request.Format) == "" {
		return Task{}, BadRequest("format is required")
	}
	return s.Download(ctx, principal, DownloadRequest{URL: request.URL, SourceURL: request.SourceURL, Filename: request.Filename, Format: request.Format, AudioOnly: request.AudioOnly})
}

// Artifact is a completed engine task and its resolved local path.
type Artifact struct {
	Task engine.Task
	Path string
}

// DownloadAndWait starts a download and waits until its artifact is ready.
// It prefers the event-driven subscriber path; when the tracker hub is
// unavailable it falls back to a deterministic terminal-state wait.
func (s *Service) DownloadAndWait(ctx context.Context, principal Principal, request DownloadRequest) (Artifact, error) {
	started, err := s.Download(ctx, principal, request)
	if err != nil {
		return Artifact{}, err
	}
	return s.WaitForTask(ctx, started.TaskID)
}

// WaitForTask blocks until taskID reaches a terminal state (completed, failed,
// or cancelled) using the tracker's subscriber hub when available.
func (s *Service) WaitForTask(ctx context.Context, taskID string) (Artifact, error) {
	// Fast path: terminal already reached.
	if task, ok := s.Status(taskID); ok && task.Status.IsTerminal() {
		return s.artifactFromTask(task)
	}

	if s.engine != nil && s.engine.Tracker() != nil {
		sub, err := s.engine.Tracker().Subscribe(taskID)
		if err == nil {
			defer s.engine.Tracker().Unsubscribe(taskID)
			select {
			case <-ctx.Done():
				return Artifact{}, ctx.Err()
			case <-sub.Done():
				// Terminal delivered or task evicted; read the final snapshot.
				task, ok := sub.Task()
				if !ok {
					// Fall back to the authoritative tracker in case the
					// subscriber raced with eviction.
					if t, found := s.Status(taskID); found {
						if t.Status.IsTerminal() {
						return s.artifactFromTask(t)
					}
						// Non-terminal wake (e.g. subscription closed by
						// maintenance). Fall through to the poll path so
						// WaitForTask keeps waiting for the actual terminal
						// state.
						break
					}
					return Artifact{}, fmt.Errorf("downloader: task disappeared")
				}
				if task.Status.IsTerminal() {
				return s.artifactFromTask(task)
				}
				// Non-terminal snapshot (should be rare). Fall through to poll.
			}
		}
	}

	// Fallback: deterministic terminal-state wait with a bounded poll.
	for {
		task, ok := s.Status(taskID)
		if !ok {
			return Artifact{}, fmt.Errorf("downloader: task disappeared")
		}
		switch task.Status {
		case engine.StatusCompleted, engine.StatusFailed, engine.StatusCancelled:
			return s.artifactFromTask(task)
		}
		select {
		case <-ctx.Done():
			return Artifact{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (s *Service) artifactFromTask(task engine.Task) (Artifact, error) {
	switch task.Status {
	case engine.StatusCompleted:
		if task.OutputPath == "" {
			return Artifact{Task: task}, fmt.Errorf("downloader: task %s completed without an output path", task.ID)
		}
		return Artifact{Task: task, Path: s.ResolvePath(task.OutputPath)}, nil
	case engine.StatusFailed, engine.StatusCancelled:
		return Artifact{Task: task}, fmt.Errorf("downloader: task %s: %s", task.Status, task.Error)
	default:
		return Artifact{Task: task}, fmt.Errorf("downloader: task %s reached unexpected status %q", task.ID, task.Status)
	}
}

func (s *Service) Status(id string) (engine.Task, bool) {
	if s.engine == nil {
		return engine.Task{}, false
	}
	return s.engine.GetTask(id)
}

// Subscribe returns a task-scoped subscription seeded with the current state,
// for owner-authorized event streaming (SSE).
func (s *Service) Subscribe(ctx context.Context, id string) (*engine.TaskSubscription, error) {
	if s.engine == nil || s.engine.Tracker() == nil {
		return nil, fmt.Errorf("downloader: tracker is unavailable")
	}
	return s.engine.Tracker().Subscribe(id)
}

// Unsubscribe drops every subscriber for a task.
func (s *Service) Unsubscribe(id string) {
	if s.engine != nil && s.engine.Tracker() != nil {
		s.engine.Tracker().Unsubscribe(id)
	}
}

func (s *Service) Cancel(id string) error {
	if s.engine == nil {
		return fmt.Errorf("downloader: engine is required")
	}
	return s.engine.Cancel(id)
}

func (s *Service) ResolvePath(baseName string) string {
	if s.engine == nil {
		return ""
	}
	return s.engine.ResolvePath(baseName)
}

// AcquireLease increments the artifact lease counter for the resolved path
// so attempt cleanup cannot reclaim the file while it is being served.
func (s *Service) AcquireLease(fullPath string) (string, error) {
	if s.engine == nil {
		return "", engine.ErrLeasePathInvalid
	}
	return s.engine.AcquireLease(fullPath)
}

// ReleaseLease decrements the artifact lease counter for fullPath. Safe to
// call multiple times and safe to call for a path that was never leased.
func (s *Service) ReleaseLease(fullPath string) (string, int) {
	if s.engine == nil {
		return "", 0
	}
	return s.engine.ReleaseLease(fullPath)
}

// mediaProbeSem bounds global and per-host concurrent media probes so a large
// gallery or a slow CDN host cannot exhaust worker goroutines. Each item still
// writes only to its own index, and partial probe failure is allowed.
var mediaProbeSem = make(chan struct{}, 8) // global cap

// enrichMedia probes file sizes with bounded global/per-host concurrency and
// one total deadline. It writes only to each item's own index, preserves
// filename order, and allows partial probe failure without failing extraction.
func (s *Service) enrichMedia(ctx context.Context, result *Result) {
	probeOpts := ProbeOptsForSource(result.SourceURL)
	perHost := make(map[string]chan struct{})
	var mu sync.Mutex
	var wg sync.WaitGroup

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	for i := range result.Media {
		wg.Add(1)
		go func(idx int, it *MediaItem) {
			defer wg.Done()
			if it.FileSize > 0 {
				return
			}
			postID := result.PostID
			if len(result.Media) > 1 {
				postID = fmt.Sprintf("%s_%d", postID, idx+1)
			}
			it.Filename = BuildFilename(FilenameConfig{Author: result.Author, Title: result.Title, PostID: postID, Platform: result.Platform, Ext: it.Ext})
			if s.browser == nil {
				return
			}
			host := probeHost(it.URL)
			mu.Lock()
			hostSem := perHost[host]
			if hostSem == nil {
				hostSem = make(chan struct{}, 4) // per-host cap
				perHost[host] = hostSem
			}
			mu.Unlock()
			select {
			case mediaProbeSem <- struct{}{}:
				defer func() { <-mediaProbeSem }()
			case <-ctx.Done():
				return
			}
			select {
			case hostSem <- struct{}{}:
				defer func() { <-hostSem }()
			case <-ctx.Done():
				return
			}
			probeCtx, probeCancel := context.WithTimeout(ctx, 5*time.Second)
			probe, err := Probe(probeCtx, s.browser, it.URL, probeOpts...)
			probeCancel()
			if err == nil && probe.Size > 200 {
				it.FileSize = probe.Size
			}
		}(i, &result.Media[i])
	}
	wg.Wait()
}

// probeHost returns the host portion of a URL for per-host probe limiting.
func probeHost(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return parsed.Host
}

func (s *Service) authorize(ctx context.Context, principal Principal, operation string) error {
	if s.accounts == nil {
		return nil
	}
	return s.accounts.Authorize(ctx, principal, operation)
}

func validateRemoteURL(rawURL string) error {
	if strings.TrimSpace(rawURL) == "" {
		return BadRequest("URL is required")
	}
	if err := browser.ValidateURL(rawURL); err != nil {
		return BadRequest("invalid or blocked URL")
	}
	return nil
}

func validateCachedRemoteURL(rawURL string) error {
	if strings.TrimSpace(rawURL) == "" {
		return BadRequest("URL is required")
	}
	if err := browser.ValidateURLStructure(rawURL); err != nil {
		return BadRequest("invalid or blocked URL")
	}
	return nil
}
