package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"fetchmoona/internal/download"
	"fetchmoona/internal/media"
	"fetchmoona/internal/security"
)

// downloadHandler handles the /api/v1/download endpoints.
type downloadHandler struct {
	engine *download.Engine
	log    *slog.Logger
}

func newDownloadHandler(engine *download.Engine, log *slog.Logger) *downloadHandler {
	return &downloadHandler{engine: engine, log: log}
}

type downloadRequest struct {
	URL         string `json:"url"`
	AudioURL    string `json:"audio_url,omitempty"`
	Filename    string `json:"filename,omitempty"`
	Concurrency int    `json:"concurrency,omitempty"`
	AudioOnly   bool   `json:"audio_only,omitempty"`
	Format      string `json:"format,omitempty"`
	// Optional metadata for smart filename generation.
	Author   string `json:"author,omitempty"`
	Title    string `json:"title,omitempty"`
	Platform string `json:"platform,omitempty"`
	PostID   string `json:"post_id,omitempty"`
	Ext      string `json:"ext,omitempty"`
}

// start handles POST /api/v1/download.
func (h *downloadHandler) start(w http.ResponseWriter, r *http.Request) {
	var req downloadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if req.URL == "" {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "url is required")
		return
	}
	if err := security.ValidateURL(req.URL); err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid or blocked URL")
		return
	}

	// Validate audio_url if provided (SSRF protection).
	if req.AudioURL != "" {
		if err := security.ValidateURL(req.AudioURL); err != nil {
			respondErr(r, w, http.StatusBadRequest, "invalid_audio_url", err.Error())
			return
		}
	}

	// Generate smart filename if not explicitly provided.
	filename := req.Filename
	if filename == "" && (req.Author != "" || req.Title != "" || req.PostID != "") {
		ext := req.Ext
		if ext == "" {
			ext = media.ExtOrDefault(req.URL, "mp4")
		}
		filename = media.BuildFilename(media.FilenameConfig{
			Author:   req.Author,
			Title:    req.Title,
			PostID:   req.PostID,
			Platform: req.Platform,
			Ext:      ext,
		})
	}

	override := download.Config{
		Filename:    filename,
		Concurrency: req.Concurrency,
		Headers:     headersForURL(req.URL),
		AudioURL:    req.AudioURL,
		AudioOnly:   req.AudioOnly,
		Format:      req.Format,
	}
	id, err := h.engine.Start(r.Context(), req.URL, override)
	if err != nil {
		slog.Error("download start failed", "error", err, "url", security.RedactURL(req.URL))
		respondErr(r, w, http.StatusInternalServerError, "download_failed", "failed to start download")
		return
	}

	respondOK(r, w, map[string]string{"task_id": id})
}

// status handles GET /api/v1/download/{id}.
func (h *downloadHandler) status(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, ok := h.engine.GetTask(id)
	if !ok {
		respondErr(r, w, http.StatusNotFound, "not_found", "task not found")
		return
	}
	respondOK(r, w, task)
}

// cancel handles DELETE /api/v1/download/{id}.
func (h *downloadHandler) cancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.engine.Cancel(id); err != nil {
		respondErr(r, w, http.StatusNotFound, "not_found", "task not found or already finished")
		return
	}
	respondOK(r, w, map[string]string{"task_id": id, "status": "cancelled"})
}

// headersForURL returns platform-specific headers required for downloading from a CDN.
func headersForURL(rawURL string) map[string]string {
	return media.HeadersForCDN(rawURL)
}

// file handles GET /api/v1/download/{id}/file — serves the completed file to the client.
func (h *downloadHandler) file(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	task, ok := h.engine.GetTask(id)
	if !ok {
		respondErr(r, w, http.StatusNotFound, "not_found", "task not found")
		return
	}

	if task.Status != download.StatusCompleted {
		respondErr(r, w, http.StatusConflict, "not_ready", "download not completed yet")
		return
	}

	if task.OutputPath == "" {
		respondErr(r, w, http.StatusInternalServerError, "no_file", "output path not available")
		return
	}

	// Resolve full path — task.OutputPath is base name only (security: no path traversal).
	fullPath := h.engine.ResolvePath(task.OutputPath)

	fi, err := os.Stat(fullPath)
	if err != nil {
		h.log.Error("file serve: stat failed", "path", fullPath, "error", err)
		respondErr(r, w, http.StatusNotFound, "file_missing", "file no longer available")
		return
	}

	// Set headers for browser download.
	filename := filepath.Base(fullPath)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, filename, url.PathEscape(filename)))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", fi.Size()))

	f, err := os.Open(fullPath)
	if err != nil {
		h.log.Error("file serve: open failed", "path", fullPath, "error", err)
		respondErr(r, w, http.StatusInternalServerError, "file_error", "cannot read file")
		return
	}
	defer f.Close()

	http.ServeContent(w, r, filename, fi.ModTime(), f)
}
