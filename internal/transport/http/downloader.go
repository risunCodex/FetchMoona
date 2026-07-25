package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/downloader"
	"fetchmoona/internal/downloader/engine"
)

type mediaHandler struct{ service *downloader.Service }

func principalFromRequest(r *http.Request) downloader.Principal {
	accountID := InternalAccountIDFromContext(r.Context())
	channel := InternalChannelFromContext(r.Context())
	if channel == "" {
		// Public media routes set channel via billing middleware; web HMAC routes
		// always bind channel "web". Default conservatively for guest web callers.
		channel = "web"
	}
	return downloader.Principal{AccountID: accountID, Channel: channel, ClientIP: clientIP(r), Guest: accountID == ""}
}

func (h *mediaHandler) extract(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	result, err := h.service.Extract(r.Context(), principalFromRequest(r), downloader.ExtractRequest{URL: body.URL})
	if err != nil {
		respondServiceError(r, w, err)
		return
	}
	respondOK(r, w, result)
}

func (h *mediaHandler) download(w http.ResponseWriter, r *http.Request) {
	var body struct {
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
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	task, err := h.service.Download(r.Context(), principalFromRequest(r), downloader.DownloadRequest{URL: body.URL, AudioURL: body.AudioURL, SourceURL: body.SourceURL, Filename: body.Filename, Concurrency: body.Concurrency, Author: body.Author, Title: body.Title, Platform: body.Platform, PostID: body.PostID, Ext: body.Ext})
	if err != nil {
		respondServiceError(r, w, err)
		return
	}
	respondOK(r, w, task)
}

func (h *mediaHandler) merge(w http.ResponseWriter, r *http.Request) {
	var body struct {
		VideoURL  string `json:"video_url"`
		AudioURL  string `json:"audio_url"`
		SourceURL string `json:"source_url,omitempty"`
		Format    string `json:"format,omitempty"`
		Filename  string `json:"filename,omitempty"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	task, err := h.service.Merge(r.Context(), principalFromRequest(r), downloader.MergeRequest{VideoURL: body.VideoURL, AudioURL: body.AudioURL, SourceURL: body.SourceURL, Format: body.Format, Filename: body.Filename})
	if err != nil {
		respondServiceError(r, w, err)
		return
	}
	respondOK(r, w, task)
}

func (h *mediaHandler) convert(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL       string `json:"url"`
		SourceURL string `json:"source_url,omitempty"`
		Format    string `json:"format"`
		AudioOnly bool   `json:"audio_only,omitempty"`
		Filename  string `json:"filename,omitempty"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	task, err := h.service.Convert(r.Context(), principalFromRequest(r), downloader.ConvertRequest{URL: body.URL, SourceURL: body.SourceURL, Format: body.Format, AudioOnly: body.AudioOnly, Filename: body.Filename})
	if err != nil {
		respondServiceError(r, w, err)
		return
	}
	respondOK(r, w, task)
}

func (h *mediaHandler) status(w http.ResponseWriter, r *http.Request) {
	task, ok := h.service.Status(r.PathValue("id"))
	if !ok {
		respondErr(r, w, http.StatusNotFound, "not_found", "task not found")
		return
	}
	respondOK(r, w, task)
}
func (h *mediaHandler) cancel(w http.ResponseWriter, r *http.Request) {
	if err := h.service.Cancel(r.PathValue("id")); err != nil {
		respondServiceError(r, w, err)
		return
	}
	respondOK(r, w, map[string]string{"status": "cancelled"})
}
func (h *mediaHandler) file(w http.ResponseWriter, r *http.Request) {
	task, ok := h.service.Status(r.PathValue("id"))
	if !ok {
		respondErr(r, w, http.StatusNotFound, "not_found", "task not found")
		return
	}
	if task.Status != "completed" || task.OutputPath == "" {
		respondErr(r, w, http.StatusConflict, "not_ready", "download is not complete")
		return
	}
	path := h.service.ResolvePath(filepath.Base(task.OutputPath))
	if path == "" {
		respondErr(r, w, http.StatusNotFound, "not_found", "file not found")
		return
	}
	if _, err := os.Stat(path); err != nil {
		respondErr(r, w, http.StatusNotFound, "not_found", "file not found")
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+filepath.Base(path)+`"`)
	http.ServeFile(w, r, path)
}

func respondServiceError(r *http.Request, w http.ResponseWriter, err error) {
	// Quota exhausted → 429 with structured reset info.
	if errors.Is(err, accounts.ErrQuotaExceeded) {
		respondErr(r, w, http.StatusTooManyRequests, "quota_exhausted", "Your daily allowance has been exhausted. Sign in or upgrade for more quota allowance.")
		return
	}
	var diskErr *engine.DiskSpaceError
	if errors.As(err, &diskErr) {
		respondErr(r, w, http.StatusInsufficientStorage, "insufficient_disk", diskErr.Error())
		return
	}
	// Map engine/IP concurrent limit error to 429 instead of 500.
	if strings.Contains(err.Error(), "too many concurrent downloads") {
		respondErr(r, w, http.StatusTooManyRequests, "too_many_concurrent", "Too many concurrent downloads. Please wait and try again.")
		return
	}
	// Failed to check available disk space (syscall error, not DiskSpaceError).
	if strings.Contains(err.Error(), "failed to check disk space") {
		respondErr(r, w, http.StatusInsufficientStorage, "disk_check_failed", "Unable to verify available disk space.")
		return
	}
	// ExtractError typed mapping via errors.As (no strings.Contains).
	status, code, message := http.StatusInternalServerError, "internal_error", "The media service could not complete this request. Please try again later."
	var e *downloader.ExtractError
	if errors.As(err, &e) {
		code = string(e.Kind)
		switch e.Kind {
		case downloader.KindBadRequest:
			status, message = http.StatusBadRequest, "The media URL is invalid. Check it and try again."
		case downloader.KindUnsupported:
			status, message = http.StatusBadRequest, "This media URL is not supported."
		case downloader.KindNoMedia:
			status, message = http.StatusNotFound, "No downloadable media was found at this URL."
		case downloader.KindAuthRequired:
			status, message = http.StatusUnauthorized, "This media requires authentication and cannot be downloaded."
		case downloader.KindTimeout:
			status, message = http.StatusGatewayTimeout, "The media source took too long to respond. Please try again."
		default:
			status, message = http.StatusBadGateway, "The media source could not be processed. Please try again later."
		}
	}
	respondErr(r, w, status, code, message)
}
