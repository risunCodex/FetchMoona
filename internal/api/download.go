package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	start := time.Now()

	var req downloadRequest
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

	// Validate audio_url if provided (SSRF protection).
	if req.AudioURL != "" {
		if err := security.ValidateURL(req.AudioURL); err != nil {
			WriteError(w, http.StatusBadRequest, "invalid_audio_url", err.Error(), elapsed(start))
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
		// Log the actual error server-side, return generic message to client.
		slog.Error("download start failed", "error", err, "url", security.RedactURL(req.URL))
		WriteError(w, http.StatusInternalServerError, "download_failed", "failed to start download", elapsed(start))
		return
	}

	WriteSuccess(w, map[string]string{"task_id": id}, elapsed(start))
}

// status handles GET /api/v1/download/{id}.
func (h *downloadHandler) status(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	id := r.PathValue("id")
	task, ok := h.engine.GetTask(id)
	if !ok {
		WriteError(w, http.StatusNotFound, "not_found", "task not found", elapsed(start))
		return
	}
	WriteSuccess(w, task, elapsed(start))
}

// cancel handles DELETE /api/v1/download/{id}.
func (h *downloadHandler) cancel(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	id := r.PathValue("id")
	if err := h.engine.Cancel(id); err != nil {
		WriteError(w, http.StatusNotFound, "not_found", "task not found or already finished", elapsed(start))
		return
	}
	WriteSuccess(w, map[string]string{"task_id": id, "status": "cancelled"}, elapsed(start))
}

// progress handles GET /api/v1/download/{id}/progress via Server-Sent Events.
func (h *downloadHandler) progress(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := h.engine.GetTask(id); !ok {
		WriteError(w, http.StatusNotFound, "not_found", "task not found", 0)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteError(w, http.StatusInternalServerError, "internal_error", "streaming unsupported", 0)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	events := h.engine.Subscribe(id)

	// Max SSE connection duration to prevent indefinite connections.
	maxDuration := time.After(10 * time.Minute)

	for {
		select {
		case <-r.Context().Done():
			return
		case <-maxDuration:
			// Max SSE connection duration reached.
			fmt.Fprint(w, "event: timeout\ndata: {}\n\n")
			flusher.Flush()
			return
		case event, open := <-events:
			if !open {
				fmt.Fprint(w, "event: done\ndata: {}\n\n")
				flusher.Flush()
				return
			}
			payload, err := json.Marshal(event)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", payload)
			flusher.Flush()
		}
	}
}

// headersForURL returns platform-specific headers required for downloading from a CDN.
func headersForURL(rawURL string) map[string]string {
	lower := strings.ToLower(rawURL)
	switch {
	case strings.Contains(lower, "pximg.net"):
		return map[string]string{"Referer": "https://www.pixiv.net/"}
	case strings.Contains(lower, "tiktokcdn") || strings.Contains(lower, "tiktokv."):
		return map[string]string{"Referer": "https://www.tiktok.com/"}
	case strings.Contains(lower, "fbcdn.net") || strings.Contains(lower, "fbvideo"):
		return map[string]string{"Referer": "https://www.facebook.com/"}
	case strings.Contains(lower, "cdninstagram.com"):
		return map[string]string{"Referer": "https://www.instagram.com/"}
	case strings.Contains(lower, "twimg.com"):
		return map[string]string{"Referer": "https://x.com/"}
	case strings.Contains(lower, "pinimg.com"):
		return map[string]string{"Referer": "https://www.pinterest.com/"}
	}
	return nil
}

// file handles GET /api/v1/download/{id}/file — serves the completed file to the client.
func (h *downloadHandler) file(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	id := r.PathValue("id")

	task, ok := h.engine.GetTask(id)
	if !ok {
		WriteError(w, http.StatusNotFound, "not_found", "task not found", elapsed(start))
		return
	}

	if task.Status != download.StatusCompleted {
		WriteError(w, http.StatusConflict, "not_ready", "download not completed yet", elapsed(start))
		return
	}

	if task.OutputPath == "" {
		WriteError(w, http.StatusInternalServerError, "no_file", "output path not available", elapsed(start))
		return
	}

	// Resolve full path — task.OutputPath is base name only (security: no path traversal).
	fullPath := h.engine.ResolvePath(task.OutputPath)

	fi, err := os.Stat(fullPath)
	if err != nil {
		h.log.Error("file serve: stat failed", "path", fullPath, "error", err)
		WriteError(w, http.StatusNotFound, "file_missing", "file no longer available", elapsed(start))
		return
	}

	// Set headers for browser download.
	filename := filepath.Base(fullPath)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", fi.Size()))

	f, err := os.Open(fullPath)
	if err != nil {
		h.log.Error("file serve: open failed", "path", fullPath, "error", err)
		WriteError(w, http.StatusInternalServerError, "file_error", "cannot read file", elapsed(start))
		return
	}
	defer f.Close()

	http.ServeContent(w, r, filename, fi.ModTime(), f)
}
