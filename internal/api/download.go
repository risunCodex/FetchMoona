package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fetchmoona/internal/download"
	"fetchmoona/internal/media"
	"fetchmoona/internal/security"
)

// Download public handler — routes at /v1/.
// Web ingress (HMAC) routes at /v1/web/download/*.
type downloadHandler struct {
	engine     *download.Engine
	log        *slog.Logger
	hmacSecret string // Secret for signed file download URLs (anti-hotlinking)
}

func newDownloadHandler(engine *download.Engine, log *slog.Logger, hmacSecret string) *downloadHandler {
	return &downloadHandler{engine: engine, log: log, hmacSecret: hmacSecret}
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

// start handles POST /v1/download.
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
	ip := clientIP(r)
	id, err := h.engine.Start(r.Context(), req.URL, override, ip)
	if err != nil {
		// Distinguish per-IP limit error (429) from internal errors (500).
		if strings.Contains(err.Error(), "too many concurrent") {
			respondErr(r, w, http.StatusTooManyRequests, "ip_limit", err.Error())
			return
		}
		slog.Error("download start failed", "error", err, "url", security.RedactURL(req.URL))
		respondErr(r, w, http.StatusInternalServerError, "download_failed", "failed to start download")
		return
	}

	respondOK(r, w, map[string]string{"task_id": id})
}

// status handles GET /v1/download/{id}.
func (h *downloadHandler) status(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, ok := h.engine.GetTask(id)
	if !ok {
		respondErr(r, w, http.StatusNotFound, "not_found", "task not found")
		return
	}
	respondOK(r, w, task)
}

// cancel handles DELETE /v1/download/{id}.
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

// file handles GET /v1/download/{id}/file — serves the completed file to the client.
func (h *downloadHandler) file(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	// Validate signed URL if signature is present (anti-hotlinking).
	if signature := r.URL.Query().Get("signature"); signature != "" {
		expiresStr := r.URL.Query().Get("expires")
		if expiresStr == "" {
			respondErr(r, w, http.StatusForbidden, "invalid_signature", "missing expires parameter")
			return
		}

		expires, err := strconv.ParseInt(expiresStr, 10, 64)
		if err != nil {
			respondErr(r, w, http.StatusForbidden, "invalid_signature", "invalid expires format")
			return
		}

		// Check if signature has expired.
		if time.Now().Unix() > expires {
			respondErr(r, w, http.StatusForbidden, "signature_expired", "download link has expired")
			return
		}

		// Validate HMAC-SHA256 signature: HMAC-SHA256(taskID + expires, secret).
		if h.hmacSecret == "" {
			h.log.Warn("file serve: signature validation attempted but HMAC_SECRET not configured")
			respondErr(r, w, http.StatusInternalServerError, "signature_not_configured", "signature validation not available")
			return
		}

		payload := id + expiresStr
		mac := hmac.New(sha256.New, []byte(h.hmacSecret))
		mac.Write([]byte(payload))
		expectedSignature := hex.EncodeToString(mac.Sum(nil))

		if !hmac.Equal([]byte(signature), []byte(expectedSignature)) {
			respondErr(r, w, http.StatusForbidden, "invalid_signature", "signature verification failed")
			return
		}
	}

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
