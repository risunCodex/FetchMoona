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
	OutputPath string `json:"output_path"`
	Format     string `json:"format"`
	Size       int64  `json:"size"`
}

// merge handles POST /api/v1/merge — downloads video+audio, merges with ffmpeg.
func (h *mergeHandler) merge(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	var req mergeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "invalid JSON body", elapsed(start))
		return
	}
	if req.VideoURL == "" || req.AudioURL == "" {
		WriteError(w, http.StatusBadRequest, "bad_request", "video_url and audio_url are required", elapsed(start))
		return
	}
	if err := security.ValidateURL(req.VideoURL); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "invalid video URL", elapsed(start))
		return
	}
	if err := security.ValidateURL(req.AudioURL); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "invalid audio URL", elapsed(start))
		return
	}

	if !ffmpeg.Available() {
		WriteError(w, http.StatusServiceUnavailable, "ffmpeg_unavailable", "ffmpeg is not installed", elapsed(start))
		return
	}

	format := req.Format
	if format == "" {
		format = "mp4"
	}

	// Create workspace for this merge.
	workDir, err := workspace.TempDir("merge_")
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "internal_error", "failed to create workspace", elapsed(start))
		return
	}
	defer os.RemoveAll(workDir)

	ctx := r.Context()

	// Download video and audio concurrently.
	videoPath, audioPath, err := h.downloadPair(ctx, req.VideoURL, req.AudioURL, workDir)
	if err != nil {
		slog.Error("merge download failed", "error", err)
		WriteError(w, http.StatusBadGateway, "download_failed", "failed to download media files", elapsed(start))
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
		WriteError(w, http.StatusBadRequest, "bad_request", "invalid output filename", elapsed(start))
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
		WriteError(w, http.StatusInternalServerError, "merge_failed", "failed to merge media files", elapsed(start))
		return
	}

	h.log.Info("merge ok", slog.String("output", filename), slog.Duration("duration", time.Since(start)))
	WriteSuccess(w, mergeResponse{OutputPath: filepath.Base(outputPath), Format: format}, elapsed(start))
}

// convert handles POST /api/v1/convert — downloads file, converts with ffmpeg.
func (h *mergeHandler) convert(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	var req convertRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "invalid JSON body", elapsed(start))
		return
	}
	if req.URL == "" || req.Format == "" {
		WriteError(w, http.StatusBadRequest, "bad_request", "url and format are required", elapsed(start))
		return
	}
	if err := security.ValidateURL(req.URL); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "invalid URL", elapsed(start))
		return
	}

	if !ffmpeg.Available() {
		WriteError(w, http.StatusServiceUnavailable, "ffmpeg_unavailable", "ffmpeg is not installed", elapsed(start))
		return
	}

	// Create workspace.
	workDir, err := workspace.TempDir("convert_")
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "internal_error", "failed to create workspace", elapsed(start))
		return
	}
	defer os.RemoveAll(workDir)

	ctx := r.Context()

	// Download source.
	ext := media.ExtOrDefault(req.URL, "mp4")
	inputPath := filepath.Join(workDir, "input."+ext)
	if err := h.downloadFile(ctx, req.URL, inputPath); err != nil {
		slog.Error("convert download failed", "error", err)
		WriteError(w, http.StatusBadGateway, "download_failed", "failed to download source file", elapsed(start))
		return
	}

	// Determine output.
	filename := req.Filename
	if filename == "" {
		filename = "converted." + req.Format
	}
	filename = media.SafeFilename(filename)
	outputDir := workspace.Dir("output")
	outputPath, err := security.SafePath(outputDir, filename)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "invalid output filename", elapsed(start))
		return
	}

	// Convert.
	if err := ffmpeg.Convert(ctx, ffmpeg.ConvertConfig{
		InputPath:  inputPath,
		OutputPath: outputPath,
		Format:     req.Format,
		AudioOnly:  req.AudioOnly,
	}); err != nil {
		slog.Error("ffmpeg convert failed", "error", err)
		WriteError(w, http.StatusInternalServerError, "convert_failed", "failed to convert media file", elapsed(start))
		return
	}

	h.log.Info("convert ok", slog.String("output", filename), slog.String("format", req.Format), slog.Duration("duration", time.Since(start)))
	WriteSuccess(w, mergeResponse{OutputPath: filepath.Base(outputPath), Format: req.Format}, elapsed(start))
}

// downloadPair downloads video and audio to workDir concurrently.
func (h *mergeHandler) downloadPair(ctx context.Context, videoURL, audioURL, workDir string) (string, string, error) {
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
		err := h.downloadFile(ctx, videoURL, videoPath)
		ch <- result{err: err, path: videoPath}
	}()
	go func() {
		err := h.downloadFile(ctx, audioURL, audioPath)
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
func (h *mergeHandler) downloadFile(ctx context.Context, url, output string) error {
	id, err := h.engine.Start(ctx, url, download.Config{Filename: filepath.Base(output), OutputDir: filepath.Dir(output)})
	if err != nil {
		return err
	}

	// Use channel-based completion notification instead of polling.
	ch := h.engine.Subscribe(id)
	for {
		select {
		case <-ctx.Done():
			h.engine.Cancel(id)
			return ctx.Err()
		case ev, ok := <-ch:
			if !ok {
				// Channel closed — task finished; check final state.
				task, exists := h.engine.GetTask(id)
				if !exists || task.Status == download.StatusCompleted {
					return nil
				}
				if task.Status == download.StatusFailed {
					return fmt.Errorf("%s", task.Error)
				}
				return nil
			}
			if ev.Status == download.StatusCompleted {
				return nil
			}
			if ev.Status == download.StatusFailed {
				task, _ := h.engine.GetTask(id)
				return fmt.Errorf("%s", task.Error)
			}
		}
	}
}
