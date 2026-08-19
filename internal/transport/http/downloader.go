package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/downloader"
	"fetchmoona/internal/downloader/engine"
)

type mediaHandler struct{ service *downloader.Service }

func principalFromRequest(r *http.Request) downloader.Principal {
	accountID := InternalAccountIDFromContext(r.Context())
	channel := InternalChannelFromContext(r.Context())
	if channel == "" {
		channel = "web"
	}
	return downloader.Principal{AccountID: accountID, Channel: channel, ClientIP: clientIP(r), Guest: accountID == ""}
}

type extractRequest struct {
	URL string `json:"url"`
}

func (h *mediaHandler) extract(w http.ResponseWriter, r *http.Request) {
	body, err := DecodeJSONBody[extractRequest](w, r)
	if err != nil {
		respondDomainErr(r, w, err)
		return
	}
	if strings.TrimSpace(body.URL) == "" {
		respondDomainErr(r, w, NewDomainError(ErrorCodeInvalidField, http.StatusBadRequest, "url is required", nil, 0))
		return
	}
	result, err := h.service.Extract(r.Context(), principalFromRequest(r), downloader.ExtractRequest{URL: body.URL})
	if err != nil {
		respondServiceError(r, w, err)
		return
	}
	respondOK(r, w, result)
}

type downloadRequest struct {
	URL         string `json:"url"`
	AudioURL    string `json:"audio_url,omitempty"`
	SourceURL   string `json:"source_url,omitempty"`
	Filename    string `json:"filename,omitempty"`
	Concurrency int    `json:"concurrency,omitempty"`
	Author      string `json:"author,omitempty"`
	Title       string `json:"title,omitempty"`
	Platform    string `json:"platform,omitempty"`
	PostID      string `json:"post_id,omitempty"`
	Ext         string `json:"ext,omitempty"`
}

func (h *mediaHandler) download(w http.ResponseWriter, r *http.Request) {
	body, err := DecodeJSONBody[downloadRequest](w, r)
	if err != nil {
		respondDomainErr(r, w, err)
		return
	}
	if strings.TrimSpace(body.URL) == "" {
		respondDomainErr(r, w, NewDomainError(ErrorCodeInvalidField, http.StatusBadRequest, "url is required", nil, 0))
		return
	}
	result, err := h.service.DownloadIdempotent(r.Context(), principalFromRequest(r), downloader.DownloadRequest{URL: body.URL, AudioURL: body.AudioURL, SourceURL: body.SourceURL, Filename: body.Filename, Concurrency: body.Concurrency, Author: body.Author, Title: body.Title, Platform: body.Platform, PostID: body.PostID, Ext: body.Ext})
	if err != nil {
		respondServiceError(r, w, err)
		return
	}
	respondOK(r, w, downloader.Task{TaskID: result.TaskID})
}

type mergeRequest struct {
	VideoURL  string `json:"video_url"`
	AudioURL  string `json:"audio_url"`
	SourceURL string `json:"source_url,omitempty"`
	Format    string `json:"format,omitempty"`
	Filename  string `json:"filename,omitempty"`
}

func (h *mediaHandler) merge(w http.ResponseWriter, r *http.Request) {
	body, err := DecodeJSONBody[mergeRequest](w, r)
	if err != nil {
		respondDomainErr(r, w, err)
		return
	}
	if strings.TrimSpace(body.VideoURL) == "" || strings.TrimSpace(body.AudioURL) == "" {
		respondDomainErr(r, w, NewDomainError(ErrorCodeInvalidField, http.StatusBadRequest, "video_url and audio_url are required", nil, 0))
		return
	}
	task, err := h.service.Merge(r.Context(), principalFromRequest(r), downloader.MergeRequest{VideoURL: body.VideoURL, AudioURL: body.AudioURL, SourceURL: body.SourceURL, Format: body.Format, Filename: body.Filename})
	if err != nil {
		respondServiceError(r, w, err)
		return
	}
	respondOK(r, w, task)
}

type convertRequest struct {
	URL       string `json:"url"`
	SourceURL string `json:"source_url,omitempty"`
	Format    string `json:"format"`
	AudioOnly bool   `json:"audio_only,omitempty"`
	Filename  string `json:"filename,omitempty"`
}

func (h *mediaHandler) convert(w http.ResponseWriter, r *http.Request) {
	body, err := DecodeJSONBody[convertRequest](w, r)
	if err != nil {
		respondDomainErr(r, w, err)
		return
	}
	if strings.TrimSpace(body.URL) == "" {
		respondDomainErr(r, w, NewDomainError(ErrorCodeInvalidField, http.StatusBadRequest, "url is required", nil, 0))
		return
	}
	task, err := h.service.Convert(r.Context(), principalFromRequest(r), downloader.ConvertRequest{URL: body.URL, SourceURL: body.SourceURL, Format: body.Format, AudioOnly: body.AudioOnly, Filename: body.Filename})
	if err != nil {
		respondServiceError(r, w, err)
		return
	}
	respondOK(r, w, task)
}

// authorizeTaskAccess is defense in depth: it verifies the current principal
// owns the task before any status/cancel/file detail is returned. Wrong-owner
// and unknown tasks both map to the same non-enumerating 404.
func (h *mediaHandler) authorizeTaskAccess(r *http.Request, task engine.Task) bool {
	if err := h.service.AuthorizeTask(principalFromRequest(r), task); err != nil {
		return false
	}
	return true
}

// subscribe handles GET /v1/web/download/{id}/events — an owner-authorized
// Server-Sent Events stream emitting safe task snapshots with bounded heartbeats
// and a terminal close. It honours client disconnect and per-request cancellation.
func (h *mediaHandler) subscribe(w http.ResponseWriter, r *http.Request) {
	task, ok := h.service.Status(r.PathValue("id"))
	if !ok {
		respondDomainErr(r, w, NewDomainError(ErrorCodeNotFound, http.StatusNotFound, "task not found", nil, 0))
		return
	}
	if !h.authorizeTaskAccess(r, task) {
		respondDomainErr(r, w, NewDomainError(ErrorCodeNotFound, http.StatusNotFound, "task not found", nil, 0))
		return
	}

	sub, err := h.service.Subscribe(r.Context(), r.PathValue("id"))
	if err != nil {
		respondServiceError(r, w, err)
		return
	}
	defer h.service.Unsubscribe(r.PathValue("id"))

	flusher, ok := w.(http.Flusher)
	if !ok {
		respondDomainErr(r, w, NewDomainError(ErrorCodeServiceError, http.StatusInternalServerError, "streaming unsupported", nil, 0))
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Write the current snapshot immediately.
	if t, found := sub.Task(); found {
		WriteSSESnapshot(w, t)
		flusher.Flush()
	}

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-sub.Done():
			// Terminal state delivered; write the final snapshot then close.
			if t, found := sub.Task(); found {
				WriteSSESnapshot(w, t)
				fmt.Fprintf(w, "event: close\ndata: {}\n\n")
			}
			flusher.Flush()
			return
		case <-heartbeat.C:
			_, _ = fmt.Fprintf(w, ": keep-alive\n\n")
			flusher.Flush()
		}
	}
}

// WriteSSESnapshot writes a safe task snapshot as an SSE data frame. It never
// leaks URLs, paths, cookies, or headers.
func WriteSSESnapshot(w http.ResponseWriter, t engine.Task) {
	safe := struct {
		ID          string        `json:"id"`
		Status      engine.Status `json:"status"`
		TotalSize   int64         `json:"total_size,omitempty"`
		Downloaded  int64         `json:"downloaded"`
		ChunksTotal int           `json:"chunks_total"`
		ChunksDone  int           `json:"chunks_done"`
		Error       string        `json:"error,omitempty"`
	}{
		ID: t.ID, Status: t.Status, TotalSize: t.TotalSize, Downloaded: t.Downloaded,
		ChunksTotal: t.ChunksTotal, ChunksDone: t.ChunksDone, Error: t.Error,
	}
	data, _ := json.Marshal(safe)
	_, _ = fmt.Fprintf(w, "event: task\ndata: %s\n\n", data)
}

func (h *mediaHandler) status(w http.ResponseWriter, r *http.Request) {
	task, ok := h.service.Status(r.PathValue("id"))
	if !ok {
		respondDomainErr(r, w, NewDomainError(ErrorCodeNotFound, http.StatusNotFound, "task not found", nil, 0))
		return
	}
	if !h.authorizeTaskAccess(r, task) {
		respondDomainErr(r, w, NewDomainError(ErrorCodeNotFound, http.StatusNotFound, "task not found", nil, 0))
		return
	}
	respondOK(r, w, task)
}

func (h *mediaHandler) cancel(w http.ResponseWriter, r *http.Request) {
	task, ok := h.service.Status(r.PathValue("id"))
	if !ok {
		respondDomainErr(r, w, NewDomainError(ErrorCodeNotFound, http.StatusNotFound, "task not found", nil, 0))
		return
	}
	if !h.authorizeTaskAccess(r, task) {
		respondDomainErr(r, w, NewDomainError(ErrorCodeNotFound, http.StatusNotFound, "task not found", nil, 0))
		return
	}
	if err := h.service.Cancel(r.PathValue("id")); err != nil {
		respondServiceError(r, w, err)
		return
	}
	respondOK(r, w, map[string]string{"status": "cancelled"})
}

func (h *mediaHandler) file(w http.ResponseWriter, r *http.Request) {
	task, ok := h.service.Status(r.PathValue("id"))
	if !ok {
		respondDomainErr(r, w, NewDomainError(ErrorCodeNotFound, http.StatusNotFound, "task not found", nil, 0))
		return
	}
	if !h.authorizeTaskAccess(r, task) {
		respondDomainErr(r, w, NewDomainError(ErrorCodeNotFound, http.StatusNotFound, "task not found", nil, 0))
		return
	}
	if task.Status != "completed" || task.OutputPath == "" {
		respondDomainErr(r, w, NewDomainError(ErrorCodeConflict, http.StatusConflict, "download is not complete", nil, 0))
		return
	}
	path := h.service.ResolvePath(filepath.Base(task.OutputPath))
	if path == "" {
		respondDomainErr(r, w, NewDomainError(ErrorCodeNotFound, http.StatusNotFound, "file not found", nil, 0))
		return
	}
	if _, err := os.Stat(path); err != nil {
		respondDomainErr(r, w, NewDomainError(ErrorCodeNotFound, http.StatusNotFound, "file not found", nil, 0))
		return
	}
	// Acquire a lease around the serve so concurrent cleanup cannot delete
	// the file while http.ServeFile is streaming it. The lease is released
	// after the response completes regardless of the outcome.
	leasePath, err := h.service.AcquireLease(path)
	if err != nil {
		respondDomainErr(r, w, NewDomainError(ErrorCodeNotFound, http.StatusNotFound, "file not found", nil, 0))
		return
	}
	defer h.service.ReleaseLease(leasePath)
	w.Header().Set("Content-Disposition", `attachment; filename="`+filepath.Base(path)+`"`)
	http.ServeFile(w, r, path)
}

// respondServiceError maps service/engine errors to typed domain errors.
// It no longer uses strings.Contains for domain classification.
func respondServiceError(r *http.Request, w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accounts.ErrQuotaExceeded):
		respondDomainErr(r, w, NewDomainError(ErrorCodeQuotaExhausted, http.StatusTooManyRequests, "Your daily allowance has been exhausted. Sign in or upgrade for more quota allowance.", err, 0))
		return
	}

	var diskErr *engine.DiskSpaceError
	if errors.As(err, &diskErr) {
		respondDomainErr(r, w, NewDomainError(ErrorCodeInsufficientDisk, http.StatusInsufficientStorage, "Not enough disk space available to start this download.", err, 0))
		return
	}

	var e *downloader.ExtractError
	if errors.As(err, &e) {
		status, code, message := http.StatusBadGateway, ErrorCodeProviderUpstream, "The media source could not be processed. Please try again later."
		switch e.Kind {
		case downloader.KindBadRequest:
			status, code, message = http.StatusBadRequest, ErrorCodeInvalidRequest, "The media URL is invalid. Check it and try again."
		case downloader.KindUnsupported:
			status, code, message = http.StatusBadRequest, ErrorCodeInvalidRequest, "This media URL is not supported."
		case downloader.KindNoMedia:
			status, code, message = http.StatusNotFound, ErrorCodeNotFound, "No downloadable media was found at this URL."
		case downloader.KindAuthRequired:
			status, code, message = http.StatusUnauthorized, ErrorCodeUnauthorized, "This media requires authentication and cannot be downloaded."
		case downloader.KindTimeout:
			status, code, message = http.StatusGatewayTimeout, ErrorCodeProviderTimeout, "The media source took too long to respond. Please try again."
		}
		respondDomainErr(r, w, NewDomainError(code, status, message, err, 0))
		return
	}

	// Map residual engine concurrency/dependency failures with stable codes.
	// Engine-specific typed errors (Task 7-13 add CapacityError/DependencyError)
	// are not yet defined; unknown engine failures map to the redacted
	// internal_error envelope. When those types land, add errors.As branches
	// here instead of introducing strings.Contains classification.
	respondDomainErr(r, w, NewDomainError(ErrorCodeServiceError, http.StatusInternalServerError, "The media service could not complete this request. Please try again later.", fmt.Errorf("media service error: %w", err), 0))
}
