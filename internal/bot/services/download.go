package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"fetchmoona/internal/bot/config"
	"fetchmoona/internal/usage"
)

type DownloadService struct {
	cfg    *config.Config
	client *http.Client
}

type ExtractResponse struct {
	Success bool   `json:"success"`
	Data    *Media `json:"data"`
	Error   string `json:"error"`
}

type Media struct {
	Title    string   `json:"title"`
	Platform string   `json:"platform"`
	Duration int      `json:"duration"`
	Formats  []Format `json:"formats"`
	Items    []Item   `json:"media"`
}

type Item struct {
	Sources []Format `json:"sources"`
}

type Format struct {
	Quality       string `json:"quality"`
	URL           string `json:"url"`
	Size          int64  `json:"size"`
	FileSizeBytes int64  `json:"file_size_bytes"`
}

func NewDownloadService(cfg *config.Config) *DownloadService {
	return &DownloadService{
		cfg:    cfg,
		client: &http.Client{Timeout: cfg.DownloadTimeout},
	}
}

func (s *DownloadService) Extract(ctx context.Context, url string) (*Media, error) {
	body, _ := json.Marshal(map[string]string{"url": url})
	req, _ := http.NewRequestWithContext(ctx, "POST", s.cfg.FetchmoonaURL+"/extract", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if s.cfg.FetchmoonaKey != "" {
		req.Header.Set("X-API-Key", s.cfg.FetchmoonaKey)
	}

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
		return nil, errors.New(result.Error)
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

func (s *DownloadService) Download(ctx context.Context, url string) (io.ReadCloser, int64, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, 0, fmt.Errorf("download failed with status %d", resp.StatusCode)
	}
	if resp.ContentLength > s.cfg.MaxFileSize {
		resp.Body.Close()
		return nil, 0, fmt.Errorf("file too large")
	}

	return resp.Body, resp.ContentLength, nil
}

func (s *DownloadService) RecordDownload(ctx context.Context, userSvc *UserService, userID string, platform, url string, success bool) error {
	return usage.WriteEvent(ctx, userSvc.DB(), usage.Event{
		Channel:          "bot",
		ActorType:        "user",
		UserID:           userID,
		Action:           "download",
		PlatformResolved: platform,
		Success:          success,
		Metadata: map[string]any{
			"url": strings.TrimSpace(url),
		},
	})
}
