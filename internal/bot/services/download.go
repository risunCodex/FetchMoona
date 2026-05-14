package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"fetchmoona/internal/bot/config"
	"fetchmoona/internal/platform/probe"
	runtime "fetchmoona/internal/runtime"
	"fetchmoona/internal/usage"
)

type DownloadService struct {
	cfg    *config.Config
	client *http.Client
}

type ResponseError struct {
	Kind    string `json:"kind"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type ExtractResponse struct {
	Success bool          `json:"success"`
	Data    *Media        `json:"data"`
	Error   ResponseError `json:"error"`
}

func (e *ResponseError) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*e = ResponseError{}
		return nil
	}

	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		*e = ResponseError{Message: strings.TrimSpace(str)}
		return nil
	}

	type alias ResponseError
	var parsed alias
	if err := json.Unmarshal(data, &parsed); err == nil {
		*e = ResponseError{
			Kind:    strings.TrimSpace(parsed.Kind),
			Code:    strings.TrimSpace(parsed.Code),
			Message: strings.TrimSpace(parsed.Message),
		}
		return nil
	}

	*e = ResponseError{}
	return nil
}

func (e ResponseError) String() string {
	switch {
	case strings.TrimSpace(e.Message) != "":
		return strings.TrimSpace(e.Message)
	case strings.TrimSpace(e.Code) != "":
		return strings.TrimSpace(e.Code)
	case strings.TrimSpace(e.Kind) != "":
		return strings.TrimSpace(e.Kind)
	default:
		return "extract request failed"
	}
}

type flexibleText string

func (f *flexibleText) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = ""
		return nil
	}

	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		*f = flexibleText(strings.TrimSpace(str))
		return nil
	}

	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err == nil {
		for _, key := range []string{"username", "screen_name", "handle", "name", "title", "display_name", "full_name"} {
			if value, ok := obj[key].(string); ok && strings.TrimSpace(value) != "" {
				*f = flexibleText(strings.TrimSpace(value))
				return nil
			}
		}
		*f = ""
		return nil
	}

	*f = ""
	return nil
}

type Media struct {
	Title          string       `json:"title"`
	Platform       string       `json:"platform"`
	ExtractProfile string       `json:"extract_profile"`
	Filename       string       `json:"filename"`
	ThumbnailURL   string       `json:"thumbnail_url"`
	Author         flexibleText `json:"author"`
	Username       flexibleText `json:"username"`
	Uploader       flexibleText `json:"uploader"`
	Channel        flexibleText `json:"channel"`
	Duration       int          `json:"duration"`
	Formats        []Format     `json:"formats"`
	Items          []Item       `json:"media"`
}

type Item struct {
	ThumbnailURL string   `json:"thumbnail_url"`
	Sources      []Format `json:"sources"`
}

type Format struct {
	Quality       string `json:"quality"`
	URL           string `json:"url"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	Size          int64  `json:"size"`
	FileSizeBytes int64  `json:"file_size_bytes"`
	MIMEType      string `json:"mime_type"`
}

type PreparedDownload struct {
	FilePath    string
	FileName    string
	ContentType string
	Title       string
	Platform    string
	SourceURL   string
	Quality     string
	SizeBytes   int64
	LimitBytes  int64
	FallbackURL string
	Estimated   bool
}

type PreparedAlbum struct {
	Items       []*PreparedDownload
	TotalBytes  int64
	LimitBytes  int64
	FallbackURL string
}

type SendPolicyDecision struct {
	AllowUpload bool
	SizeBytes   int64
	LimitBytes  int64
}

var genericTelegramPlatformWhitelist = map[string]struct{}{
	"pinterest":  {},
	"soundcloud": {},
}

func NewDownloadService(cfg *config.Config) *DownloadService {
	client := NewHTTPClient(cfg.BotUserAgent, cfg.DownloadTimeout)
	return &DownloadService{
		cfg:    cfg,
		client: client,
	}
}

func NewHTTPClient(userAgent string, timeout time.Duration) *http.Client {
	client := &http.Client{Timeout: timeout}
	client.Transport = withDefaultUserAgent(http.DefaultTransport, userAgent)
	return client
}

func (s *DownloadService) Extract(ctx context.Context, rawURL string) (*Media, error) {
	body, _ := json.Marshal(map[string]string{"url": rawURL})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.FetchmoonaURL+"/extract", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	s.applyBackendHeaders(req)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result ExtractResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}

	if !result.Success {
		return nil, errors.New(result.Error.String())
	}

	if result.Data != nil && len(result.Data.Formats) == 0 {
		for _, item := range result.Data.Items {
			for _, source := range item.Sources {
				if source.Size == 0 {
					source.Size = source.FileSizeBytes
				}
				result.Data.Formats = append(result.Data.Formats, source)
			}
		}
	}

	return result.Data, nil
}

func (s *DownloadService) PrepareDownload(ctx context.Context, media *Media, selected Format, fallbackURL string) (*PreparedDownload, error) {
	if media == nil {
		return nil, errors.New("media is required")
	}
	if strings.TrimSpace(selected.URL) == "" {
		return nil, errors.New("download url is required")
	}

	estimatedSize := selected.Size
	if estimatedSize <= 0 {
		estimatedSize = selected.FileSizeBytes
	}

	finalSize := s.probeRemoteSize(ctx, selected.URL)
	if finalSize > 0 {
		decision := s.EvaluateSendPolicy(finalSize)
		if !decision.AllowUpload {
			return &PreparedDownload{
				Title:       media.Title,
				Platform:    media.Platform,
				SourceURL:   selected.URL,
				Quality:     selected.Quality,
				SizeBytes:   finalSize,
				LimitBytes:  decision.LimitBytes,
				FallbackURL: firstNonEmpty(fallbackURL, media.SourceURL()),
			}, nil
		}
	}

	prepared, err := s.downloadToTemp(ctx, media, selected, fallbackURL)
	if err != nil {
		return nil, err
	}
	if prepared.SizeBytes <= 0 {
		prepared.SizeBytes = estimatedSize
		prepared.Estimated = prepared.SizeBytes > 0
	}
	prepared.LimitBytes = s.cfg.MaxFileSize

	if !s.EvaluateSendPolicy(prepared.SizeBytes).AllowUpload {
		return prepared, nil
	}
	return prepared, nil
}

func (s *DownloadService) EvaluateSendPolicy(sizeBytes int64) SendPolicyDecision {
	return SendPolicyDecision{
		AllowUpload: sizeBytes > 0 && sizeBytes <= s.cfg.MaxFileSize,
		SizeBytes:   sizeBytes,
		LimitBytes:  s.cfg.MaxFileSize,
	}
}

func (s *DownloadService) EvaluateAlbumPolicy(totalBytes int64, items []*PreparedDownload) SendPolicyDecision {
	if totalBytes <= 0 || totalBytes > s.cfg.MaxFileSize {
		return SendPolicyDecision{AllowUpload: false, SizeBytes: totalBytes, LimitBytes: s.cfg.MaxFileSize}
	}
	for _, item := range items {
		if item == nil || item.SizeBytes <= 0 || item.SizeBytes > s.cfg.MaxFileSize {
			return SendPolicyDecision{AllowUpload: false, SizeBytes: totalBytes, LimitBytes: s.cfg.MaxFileSize}
		}
	}
	return SendPolicyDecision{AllowUpload: true, SizeBytes: totalBytes, LimitBytes: s.cfg.MaxFileSize}
}

func (s *DownloadService) MaxUploadLimit() int64 {
	if s == nil || s.cfg == nil {
		return 0
	}
	return s.cfg.MaxFileSize
}

func (s *DownloadService) SupportsTelegramDirect(media *Media) bool {
	if media == nil {
		return false
	}
	profile := strings.ToLower(strings.TrimSpace(media.ExtractProfile))
	platform := strings.ToLower(strings.TrimSpace(media.Platform))
	if profile == "native" {
		return true
	}
	if profile != "generic" {
		return false
	}
	_, ok := genericTelegramPlatformWhitelist[platform]
	return ok
}

func (s *DownloadService) CleanupPreparedDownload(prepared *PreparedDownload) {
	if prepared == nil || strings.TrimSpace(prepared.FilePath) == "" {
		return
	}
	_ = os.Remove(prepared.FilePath)
	_ = os.Remove(filepath.Dir(prepared.FilePath))
}

func (s *DownloadService) CleanupPreparedAlbum(album *PreparedAlbum) {
	if album == nil {
		return
	}
	for _, item := range album.Items {
		s.CleanupPreparedDownload(item)
	}
}

func (s *DownloadService) SupportsAlbum(media *Media) bool {
	if media == nil || len(media.Items) < 2 {
		return false
	}
	count := 0
	for _, item := range media.Items {
		if len(item.Sources) == 0 {
			continue
		}
		count++
	}
	return count > 1
}

func (s *DownloadService) AvailableQualities(media *Media) []string {
	if media == nil {
		return nil
	}
	seen := make(map[string]struct{})
	qualities := make([]string, 0)
	add := func(q string) {
		q = strings.TrimSpace(q)
		if q == "" {
			return
		}
		if _, ok := seen[q]; ok {
			return
		}
		seen[q] = struct{}{}
		qualities = append(qualities, q)
	}
	for _, f := range media.Formats {
		add(f.Quality)
	}
	for _, item := range media.Items {
		for _, src := range item.Sources {
			add(src.Quality)
		}
	}
	return qualities
}

func (s *DownloadService) PrepareAlbum(ctx context.Context, media *Media, quality string, fallbackURL string) (*PreparedAlbum, error) {
	if media == nil {
		return nil, errors.New("media is required")
	}
	items := make([]*PreparedDownload, 0, len(media.Items))
	var total int64
	for _, item := range media.Items {
		selected, ok := chooseFormatForQuality(item.Sources, quality)
		if !ok {
			continue
		}
		prepared, err := s.PrepareDownload(ctx, media, selected, fallbackURL)
		if err != nil {
			s.CleanupPreparedAlbum(&PreparedAlbum{Items: items})
			return nil, err
		}
		items = append(items, prepared)
		if prepared != nil {
			total += prepared.SizeBytes
		}
	}
	if len(items) == 0 {
		return nil, errors.New("no album items available")
	}
	return &PreparedAlbum{Items: items, TotalBytes: total, LimitBytes: s.cfg.MaxFileSize, FallbackURL: firstNonEmpty(fallbackURL, media.SourceURL())}, nil
}

func (s *DownloadService) downloadToTemp(ctx context.Context, media *Media, selected Format, fallbackURL string) (*PreparedDownload, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, selected.URL, nil)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(s.cfg.BotUserAgent) != "" {
		req.Header.Set("User-Agent", s.cfg.BotUserAgent)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download failed with status %d", resp.StatusCode)
	}

	dir, err := runtime.EnsureSubdir("bot-downloads")
	if err != nil {
		return nil, err
	}
	fileName := buildFileName(media, selected, resp)
	tmpFile, err := os.CreateTemp(dir, "bot-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmpFile.Name())
		}
	}()

	if _, err = io.Copy(tmpFile, resp.Body); err != nil {
		_ = tmpFile.Close()
		return nil, err
	}
	if err = tmpFile.Close(); err != nil {
		return nil, err
	}
	info, err := os.Stat(tmpFile.Name())
	if err != nil {
		return nil, err
	}

	return &PreparedDownload{
		FilePath:    tmpFile.Name(),
		FileName:    fileName,
		ContentType: normalizedContentType(resp.Header.Get("Content-Type"), selected.MIMEType),
		Title:       media.Title,
		Platform:    media.Platform,
		SourceURL:   selected.URL,
		Quality:     selected.Quality,
		SizeBytes:   info.Size(),
		FallbackURL: firstNonEmpty(fallbackURL, media.SourceURL()),
		LimitBytes:  s.cfg.MaxFileSize,
		Estimated:   false,
	}, nil
}

func (s *DownloadService) probeRemoteSize(ctx context.Context, rawURL string) int64 {
	headers := map[string]string{}
	if strings.TrimSpace(s.cfg.BotUserAgent) != "" {
		headers["User-Agent"] = s.cfg.BotUserAgent
	}
	return probe.SizeWithDoer(ctx, s.client, rawURL, headers)
}

func (s *DownloadService) applyBackendHeaders(req *http.Request) {
	if req == nil {
		return
	}
	if s.cfg.FetchmoonaKey != "" {
		req.Header.Set("X-API-Key", s.cfg.FetchmoonaKey)
	}
	if strings.TrimSpace(s.cfg.BotUserAgent) != "" {
		req.Header.Set("User-Agent", s.cfg.BotUserAgent)
	}
}

func (s *DownloadService) RecordDownload(ctx context.Context, userSvc *UserService, userID string, platform, rawURL string, bytesOut int64, success bool, metadata map[string]any) error {
	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata["telegram_download"] = true
	return usage.WriteEvent(ctx, userSvc.DB(), usage.Event{
		Channel:          "bot",
		ActorType:        "user",
		UserID:           userID,
		Action:           "download",
		PlatformResolved: platform,
		BytesOut:         bytesOut,
		Success:          success,
		Metadata:         withRawURL(metadata, rawURL),
	})
}

func withRawURL(metadata map[string]any, rawURL string) map[string]any {
	metadata["url"] = strings.TrimSpace(rawURL)
	return metadata
}

func (m *Media) SourceURL() string {
	for _, format := range m.Formats {
		if strings.TrimSpace(format.URL) != "" {
			return format.URL
		}
	}
	return ""
}

func (s *DownloadService) BuildDownAriaFallbackURL(sourceURL string) string {
	base := strings.TrimRight(strings.TrimSpace(s.cfg.DownAriaURL), "/")
	if base == "" || strings.TrimSpace(sourceURL) == "" {
		return ""
	}
	return base + "/?url=" + url.QueryEscape(strings.TrimSpace(sourceURL))
}

func buildFileName(media *Media, selected Format, resp *http.Response) string {
	if name := fileNameFromDisposition(resp); name != "" {
		return name
	}
	base := sanitizeFileName(firstNonEmpty(media.Filename, media.Title, selected.Quality, "download"))
	ext := fileExtension(selected, resp)
	// Don't add extension if base already has a valid media extension
	if ext != "" && !strings.HasSuffix(strings.ToLower(base), strings.ToLower(ext)) {
		// Skip adding fallback .bin if base already has a known media extension
		if ext == ".bin" && hasKnownMediaExtension(base) {
			return base
		}
		return base + ext
	}
	return base
}

func hasKnownMediaExtension(filename string) bool {
	ext := strings.ToLower(path.Ext(filename))
	switch ext {
	case ".mp4", ".m4v", ".mov", ".webm", ".mkv", ".avi", ".flv",
		".mp3", ".m4a", ".aac", ".ogg", ".opus", ".wav", ".flac",
		".jpg", ".jpeg", ".png", ".gif", ".webp":
		return true
	}
	return false
}

func fileNameFromDisposition(resp *http.Response) string {
	if resp == nil {
		return ""
	}
	cd := strings.TrimSpace(resp.Header.Get("Content-Disposition"))
	if cd == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(cd)
	if err != nil {
		return ""
	}
	return sanitizeFileName(firstNonEmpty(params["filename*"], params["filename"]))
}

func fileExtension(selected Format, resp *http.Response) string {
	if selected.URL != "" {
		if ext := path.Ext(parseURLPath(selected.URL)); ext != "" {
			return ext
		}
	}
	contentType := normalizedContentType("", selected.MIMEType)
	if resp != nil {
		contentType = normalizedContentType(resp.Header.Get("Content-Type"), contentType)
	}
	if exts, _ := mime.ExtensionsByType(contentType); len(exts) > 0 {
		return exts[0]
	}
	return ".bin"
}

func parseURLPath(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed == nil {
		return ""
	}
	return parsed.Path
}

func sanitizeFileName(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "download"
	}
	replacer := strings.NewReplacer("<", "_", ">", "_", ":", "_", "\"", "_", "/", "_", "\\", "_", "|", "_", "?", "_", "*", "_")
	value = replacer.Replace(value)
	value = strings.Trim(value, ". ")
	if value == "" {
		return "download"
	}
	return value
}

func normalizedContentType(primary, fallback string) string {
	if value := strings.TrimSpace(primary); value != "" {
		if idx := strings.Index(value, ";"); idx >= 0 {
			return strings.TrimSpace(value[:idx])
		}
		return value
	}
	return strings.TrimSpace(fallback)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func chooseFormatForQuality(formats []Format, quality string) (Format, bool) {
	quality = strings.TrimSpace(quality)
	if quality == "" {
		if len(formats) == 0 {
			return Format{}, false
		}
		best := formats[0]
		for _, f := range formats[1:] {
			if qualityRank(f.Quality) > qualityRank(best.Quality) {
				best = f
			}
		}
		return best, true
	}
	for _, f := range formats {
		if strings.EqualFold(strings.TrimSpace(f.Quality), quality) {
			return f, true
		}
	}
	if len(formats) == 0 {
		return Format{}, false
	}
	best := formats[0]
	for _, f := range formats[1:] {
		if qualityRank(f.Quality) > qualityRank(best.Quality) {
			best = f
		}
	}
	return best, true
}

func qualityRank(quality string) int {
	quality = strings.ToLower(strings.TrimSpace(quality))
	if quality == "" {
		return 0
	}
	if strings.Contains(quality, "audio") || strings.Contains(quality, "mp3") {
		return -1
	}
	var score int
	for _, r := range quality {
		if r >= '0' && r <= '9' {
			score = score*10 + int(r-'0')
		}
	}
	if score > 0 {
		return score
	}
	if strings.Contains(quality, "4k") {
		return 2160
	}
	if strings.Contains(quality, "2k") {
		return 1440
	}
	if strings.Contains(quality, "fhd") {
		return 1080
	}
	if strings.Contains(quality, "hd") {
		return 720
	}
	if strings.Contains(quality, "sd") {
		return 480
	}
	return 1
}

type userAgentTransport struct {
	base      http.RoundTripper
	userAgent string
}

func withDefaultUserAgent(base http.RoundTripper, userAgent string) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &userAgentTransport{base: base, userAgent: strings.TrimSpace(userAgent)}
}

func (t *userAgentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	cloned.Header = req.Header.Clone()
	if strings.TrimSpace(cloned.Header.Get("User-Agent")) == "" && t.userAgent != "" {
		cloned.Header.Set("User-Agent", t.userAgent)
	}
	return t.base.RoundTrip(cloned)
}
