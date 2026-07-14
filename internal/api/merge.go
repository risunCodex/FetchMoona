package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"fetchmoona/internal/download"
	"fetchmoona/internal/ffmpeg"
	"fetchmoona/internal/media"
	"fetchmoona/internal/security"
	"fetchmoona/internal/workspace"
)

// mergeHandler handles POST /api/v1/merge and POST /api/v1/convert.
type mergeHandler struct {
	engine *download.Engine
	log    *slog.Logger
}

func newMergeHandler(engine *download.Engine, log *slog.Logger) *mergeHandler {
	return &mergeHandler{engine: engine, log: log}
}

type mergeRequest struct {
	VideoURL string `json:"video_url"`
	AudioURL string `json:"audio_url"`
	Format   string `json:"format,omitempty"` // default: mp4
	Filename string `json:"filename,omitempty"`
}

type convertRequest struct {
	URL       string `json:"url"`
	Format    string `json:"format"` // target: mp3, m4a, opus, webm, mp4
	AudioOnly bool   `json:"audio_only,omitempty"`
	Filename  string `json:"filename,omitempty"`
}

type mergeResponse struct {
	OutputPath string `json:"-"`
	Format     string `json:"format"`
	Size       int64  `json:"size"`
}

// merge handles POST /api/v1/merge — downloads video+audio, merges with ffmpeg.
func (h *mergeHandler) merge(w http.ResponseWriter, r *http.Request) {
	var req mergeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if req.VideoURL == "" || req.AudioURL == "" {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "video_url and audio_url are required")
		return
	}
	if err := security.ValidateURL(req.VideoURL); err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid video URL")
		return
	}
	if err := security.ValidateURL(req.AudioURL); err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid audio URL")
		return
	}

	if !ffmpeg.Available() {
		respondErr(r, w, http.StatusServiceUnavailable, "ffmpeg_unavailable", "ffmpeg is not installed")
		return
	}

	format, err := ffmpeg.ValidateMergeFormat(req.Format)
	if err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "unsupported merge format")
		return
	}

	// Create workspace for this merge.
	workDir, err := workspace.TempDir("merge_")
	if err != nil {
		respondErr(r, w, http.StatusInternalServerError, "internal_error", "failed to create workspace")
		return
	}
	defer os.RemoveAll(workDir)

	ctx := r.Context()
	ip := clientIP(r)

	// Download video and audio concurrently.
	videoPath, audioPath, err := h.downloadPair(ctx, req.VideoURL, req.AudioURL, workDir, ip)
	if err != nil {
		slog.Error("merge download failed", "error", err)
		respondErr(r, w, http.StatusBadGateway, "download_failed", "failed to download media files")
		return
	}

	// Determine output filename.
	filename := req.Filename
	if filename == "" {
		filename = "merged." + format
	}
	filename = media.SafeFilename(filename)
	outputDir := workspace.Dir("output")
	outputPath, err := security.SafePath(outputDir, filename)
	if err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid output filename")
		return
	}

	// Merge.
	if err := ffmpeg.Merge(ctx, ffmpeg.MergeConfig{
		VideoPath:  videoPath,
		AudioPath:  audioPath,
		OutputPath: outputPath,
		Format:     format,
	}); err != nil {
		slog.Error("ffmpeg merge failed", "error", err)
		respondErr(r, w, http.StatusInternalServerError, "merge_failed", "failed to merge media files")
		return
	}

	h.log.Info("merge ok", slog.String("output", filename), slog.Duration("duration", time.Since(startTimeFromCtx(r.Context()))))
	respondOK(r, w, mergeResponse{OutputPath: filepath.Base(outputPath), Format: format})
}

// convert handles POST /api/v1/convert — downloads file, converts with ffmpeg.
func (h *mergeHandler) convert(w http.ResponseWriter, r *http.Request) {
	var req convertRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if req.URL == "" || req.Format == "" {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "url and format are required")
		return
	}
	if err := security.ValidateURL(req.URL); err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid URL")
		return
	}

	if !ffmpeg.Available() {
		respondErr(r, w, http.StatusServiceUnavailable, "ffmpeg_unavailable", "ffmpeg is not installed")
		return
	}

	// Validate format BEFORE downloading so an invalid format fails fast
	// instead of wasting a full source download.
	format, err := ffmpeg.ValidateConvertFormat(req.Format, req.AudioOnly)
	if err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "unsupported convert format")
		return
	}

	// Create workspace.
	workDir, err := workspace.TempDir("convert_")
	if err != nil {
		respondErr(r, w, http.StatusInternalServerError, "internal_error", "failed to create workspace")
		return
	}
	defer os.RemoveAll(workDir)

	ctx := r.Context()
	ip := clientIP(r)

	// Download source.
	ext := media.ExtOrDefault(req.URL, "mp4")
	inputPath := filepath.Join(workDir, "input."+ext)
	if err := h.downloadFile(ctx, req.URL, inputPath, ip); err != nil {
		slog.Error("convert download failed", "error", err)
		respondErr(r, w, http.StatusBadGateway, "download_failed", "failed to download source file")
		return
	}

	// Determine output.
	filename := req.Filename
	if filename == "" {
		filename = "converted." + format
	}
	filename = media.SafeFilename(filename)
	outputDir := workspace.Dir("output")
	outputPath, err := security.SafePath(outputDir, filename)
	if err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid output filename")
		return
	}

	// Convert.
	if err := ffmpeg.Convert(ctx, ffmpeg.ConvertConfig{
		InputPath:  inputPath,
		OutputPath: outputPath,
		Format:     format,
		AudioOnly:  req.AudioOnly,
	}); err != nil {
		slog.Error("ffmpeg convert failed", "error", err)
		respondErr(r, w, http.StatusInternalServerError, "convert_failed", "failed to convert media file")
		return
	}

	h.log.Info("convert ok", slog.String("output", filename), slog.String("format", format), slog.Duration("duration", time.Since(startTimeFromCtx(r.Context()))))
	respondOK(r, w, mergeResponse{OutputPath: filepath.Base(outputPath), Format: format})
}

// downloadPair downloads video and audio to workDir concurrently.
func (h *mergeHandler) downloadPair(ctx context.Context, videoURL, audioURL, workDir, clientIP string) (string, string, error) {
	videoExt := media.ExtOrDefault(videoURL, "mp4")
	audioExt := media.ExtOrDefault(audioURL, "m4a")
	videoPath := filepath.Join(workDir, "video."+videoExt)
	audioPath := filepath.Join(workDir, "audio."+audioExt)

	type result struct {
		err  error
		path string
	}
	ch := make(chan result, 2)

	go func() {
		err := h.downloadFile(ctx, videoURL, videoPath, clientIP)
		ch <- result{err: err, path: videoPath}
	}()
	go func() {
		err := h.downloadFile(ctx, audioURL, audioPath, clientIP)
		ch <- result{err: err, path: audioPath}
	}()

	for i := 0; i < 2; i++ {
		r := <-ch
		if r.err != nil {
			return "", "", r.err
		}
	}
	return videoPath, audioPath, nil
}

// downloadFile downloads a URL to a local path using the download engine's client.
// clientIP is used for per-IP concurrent limiting.
func (h *mergeHandler) downloadFile(ctx context.Context, url, output, clientIP string) error {
	id, err := h.engine.Start(ctx, url, download.Config{Filename: filepath.Base(output), OutputDir: filepath.Dir(output)}, clientIP)
	if err != nil {
		return err
	}

	// Poll task status until terminal.
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			h.engine.Cancel(id)
			return ctx.Err()
		case <-ticker.C:
			task, exists := h.engine.GetTask(id)
			if !exists {
				return nil
			}
			if task.Status == download.StatusCompleted {
				return nil
			}
			if task.Status == download.StatusFailed {
				return fmt.Errorf("%s", task.Error)
			}
			if task.Status == download.StatusCancelled {
				return fmt.Errorf("download cancelled")
			}
		}
	}
}
