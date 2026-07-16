package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Binary paths — resolved once at init or overridden via env.
var (
	ffmpegPath  string
	ffprobePath string
)

func init() {
	ffmpegPath = findBinary("FFMPEG_PATH", "ffmpeg")
	ffprobePath = findBinary("FFPROBE_PATH", "ffprobe")
}

// Available reports whether ffmpeg is found on the system.
func Available() bool { return ffmpegPath != "" }

// ProbeAvailable reports whether ffprobe is found on the system.
func ProbeAvailable() bool { return ffprobePath != "" }

// FFmpegPath returns the resolved ffmpeg binary path.
func FFmpegPath() string { return ffmpegPath }

// FFprobePath returns the resolved ffprobe binary path.
func FFprobePath() string { return ffprobePath }

// Run executes ffmpeg with the given arguments and returns combined output.
// The context controls cancellation/timeout.
func Run(ctx context.Context, args ...string) (string, error) {
	if ffmpegPath == "" {
		return "", fmt.Errorf("ffmpeg binary not found in PATH or FFMPEG_PATH env")
	}
	return runCmd(ctx, ffmpegPath, args...)
}

// RunProbe executes ffprobe with the given arguments and returns combined output.
func RunProbe(ctx context.Context, args ...string) (string, error) {
	if ffprobePath == "" {
		return "", fmt.Errorf("ffprobe binary not found in PATH or FFPROBE_PATH env")
	}
	return runCmd(ctx, ffprobePath, args...)
}

// runCmd executes a command with minimal env and captures output.
func runCmd(ctx context.Context, binary string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = minimalEnv()

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	setupProcessGroup(cmd)

	err := cmd.Run()
	output := stdout.String() + stderr.String()

	if err != nil {
		if ctx.Err() != nil {
			return output, fmt.Errorf("cancelled: %w", ctx.Err())
		}
		return output, fmt.Errorf("exit %v: %s", err, truncate(output, 500))
	}
	return output, nil
}

// findBinary resolves a binary path: env override → PATH lookup.
func findBinary(envKey, name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	// Check env override
	if envKey != "" {
		if p, ok := os.LookupEnv(envKey); ok && p != "" {
			return p
		}
	}
	// PATH lookup
	if p, err := exec.LookPath(strings.TrimSuffix(name, ".exe")); err == nil {
		return p
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// dangerousPrefixes are ffmpeg protocol prefixes that could be abused for path injection.
var dangerousPrefixes = []string{
	"concat:", "http://", "https://", "ftp://",
	"pipe:", "data:", "crypto:", "tcp:", "udp:", "tls:",
}

// validatePath rejects paths containing ffmpeg protocol prefixes to prevent injection.
func validatePath(path string) error {
	lower := strings.ToLower(path)
	for _, prefix := range dangerousPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return fmt.Errorf("ffmpeg: path contains dangerous protocol prefix %q", prefix)
		}
	}
	return nil
}
func muxerName(format string) string {
	switch format {
	case "m4a":
		return "ipod"
	case "mkv":
		return "matroska"
	case "ts":
		return "mpegts"
	default:
		return format
	}
}

var mergeFormats = map[string]struct{}{
	"mp4": {}, "webm": {}, "mkv": {}, "mov": {},
}

var audioFormats = map[string]struct{}{
	"mp3": {}, "m4a": {}, "aac": {}, "opus": {}, "ogg": {}, "flac": {}, "wav": {},
}

var videoFormats = map[string]struct{}{
	"mp4": {}, "webm": {}, "mkv": {}, "mov": {},
}

// NormalizeFormat lowercases, trims, and strips a leading dot from a format string.
func NormalizeFormat(format string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(format)), ".")
}

// ValidateMergeFormat normalizes and validates a merge container format.
func ValidateMergeFormat(format string) (string, error) {
	format = NormalizeFormat(format)
	if format == "" {
		format = "mp4"
	}
	if _, ok := mergeFormats[format]; !ok {
		return "", fmt.Errorf("unsupported merge format %q", format)
	}
	return format, nil
}

// ValidateConvertFormat normalizes and validates a convert target format.
func ValidateConvertFormat(format string, audioOnly bool) (string, error) {
	format = NormalizeFormat(format)
	if format == "" {
		if audioOnly {
			format = "mp3"
		} else {
			format = "mp4"
		}
	}
	allowed := videoFormats
	if audioOnly {
		allowed = audioFormats
	}
	if _, ok := allowed[format]; !ok {
		return "", fmt.Errorf("unsupported convert format %q", format)
	}
	return format, nil
}

// MergeConfig configures a video+audio merge operation.
type MergeConfig struct {
	VideoPath  string // input video file
	AudioPath  string // input audio file
	OutputPath string // final output path
	Format     string // output format (mp4, webm, mkv)
}

// Merge combines a video and audio file into a single muxed output.
// Uses copy codecs (no re-encoding) for speed.
func Merge(ctx context.Context, cfg MergeConfig) error {
	if !Available() {
		return fmt.Errorf("merge: ffmpeg binary not found, install ffmpeg to enable media merging")
	}

	// Validate paths against ffmpeg protocol injection.
	for _, p := range []string{cfg.VideoPath, cfg.AudioPath, cfg.OutputPath} {
		if err := validatePath(p); err != nil {
			return err
		}
	}

	format, err := ValidateMergeFormat(cfg.Format)
	if err != nil {
		return err
	}

	// Write to .part first, then atomic rename
	part := cfg.OutputPath + ".part"
	defer os.Remove(part)

	args := buildMergeArgs(cfg.VideoPath, cfg.AudioPath, format, part)
	output, err := Run(ctx, args...)
	if err != nil {
		return fmt.Errorf("merge failed: %w\noutput: %s", err, truncate(output, 300))
	}

	// Verify output exists and has content
	info, err := os.Stat(part)
	if err != nil || info.Size() == 0 {
		return fmt.Errorf("merge: ffmpeg produced empty or missing output file at %s", part)
	}

	// Ensure output directory exists
	if dir := filepath.Dir(cfg.OutputPath); dir != "" {
		os.MkdirAll(dir, 0o755)
	}

	return os.Rename(part, cfg.OutputPath)
}

// buildMergeArgs constructs ffmpeg arguments for a video+audio merge.
func buildMergeArgs(video, audio, format, output string) []string {
	muxer := muxerName(format)
	args := []string{
		"-y",
		"-i", video,
		"-i", audio,
		"-c:v", "copy",
		"-c:a", "copy",
		"-map", "0:v:0",
		"-map", "1:a:0",
		"-f", muxer,
	}
	// Only add -movflags for MP4/MOV containers (not webm, mkv, etc.)
	if format == "" || format == "mp4" || format == "mov" {
		args = append(args, "-movflags", "+faststart")
	}
	args = append(args, output)
	return args
}

// ConvertConfig configures a format conversion operation.
type ConvertConfig struct {
	InputPath  string // source file
	OutputPath string // destination file
	Format     string // target format (mp3, m4a, opus, webm, mp4, etc.)
	AudioOnly  bool   // extract audio only (strip video)
}

// Convert transcodes a media file to a different format using ffmpeg.
func Convert(ctx context.Context, cfg ConvertConfig) error {
	if !Available() {
		return fmt.Errorf("convert: ffmpeg binary not found, install ffmpeg to enable format conversion")
	}

	// Validate paths against ffmpeg protocol injection.
	for _, p := range []string{cfg.InputPath, cfg.OutputPath} {
		if err := validatePath(p); err != nil {
			return err
		}
	}

	format, err := ValidateConvertFormat(cfg.Format, cfg.AudioOnly)
	if err != nil {
		return err
	}

	part := cfg.OutputPath + ".part"
	defer os.Remove(part)

	args := buildConvertArgs(cfg.InputPath, format, cfg.AudioOnly, part)
	output, err := Run(ctx, args...)
	if err != nil {
		return fmt.Errorf("convert failed: %w\noutput: %s", err, truncate(output, 300))
	}

	info, err := os.Stat(part)
	if err != nil || info.Size() == 0 {
		return fmt.Errorf("convert: ffmpeg produced empty or missing output file at %s", part)
	}

	if dir := filepath.Dir(cfg.OutputPath); dir != "" {
		os.MkdirAll(dir, 0o755)
	}

	return os.Rename(part, cfg.OutputPath)
}

// buildConvertArgs constructs ffmpeg arguments for format conversion.
func buildConvertArgs(input, format string, audioOnly bool, output string) []string {
	muxer := muxerName(format)

	if audioOnly {
		codec := audioCodecFor(format)
		args := []string{"-y", "-i", input, "-vn"}
		if codec == "copy" {
			args = append(args, "-c:a", "copy")
		} else {
			args = append(args, "-c:a", codec, "-b:a", audioBitrateFor(format))
		}
		args = append(args, "-f", muxer, output)
		return args
	}

	// Video conversion — prefer copy codecs, re-encode only if container incompatible
	args := []string{"-y", "-i", input}
	if canCopyToContainer(format) {
		args = append(args, "-c:v", "copy", "-c:a", "copy")
	} else {
		args = append(args, "-c:v", "libx264", "-preset", "fast", "-crf", "23")
		args = append(args, "-c:a", "aac", "-b:a", "192k")
	}
	if format == "mp4" {
		args = append(args, "-movflags", "+faststart")
	}
	args = append(args, "-f", muxer, output)
	return args
}

// audioCodecFor returns the appropriate audio codec for a target format.
func audioCodecFor(format string) string {
	switch format {
	case "mp3":
		return "libmp3lame"
	case "m4a", "aac":
		return "aac"
	case "opus":
		return "libopus"
	case "ogg":
		return "libvorbis"
	case "flac":
		return "flac"
	case "wav":
		return "pcm_s16le"
	default:
		return "copy"
	}
}

// audioBitrateFor returns a sensible default bitrate for audio formats.
func audioBitrateFor(format string) string {
	switch format {
	case "mp3":
		return "192k"
	case "m4a", "aac":
		return "192k"
	case "opus":
		return "128k"
	case "ogg":
		return "192k"
	default:
		return "192k"
	}
}

// canCopyToContainer reports whether stream copy is generally safe for this container.
func canCopyToContainer(format string) bool {
	switch format {
	case "mp4", "mkv", "mov", "ts":
		return true
	default:
		return false
	}
}

// ProbeInfo holds parsed ffprobe output for a media file.
type ProbeInfo struct {
	Duration float64 // seconds
	Streams  []StreamInfo
}

// StreamInfo describes a single stream in a media file.
type StreamInfo struct {
	Index     int
	Type      string // "video", "audio", "subtitle"
	Codec     string // codec name (h264, aac, mp3, etc.)
	Width     int
	Height    int
	Bitrate   int64
	Channels  int
	FrameRate string
}

// HasVideo reports whether the file contains a video stream (excluding cover art).
func (p ProbeInfo) HasVideo() bool {
	for _, s := range p.Streams {
		if s.Type == "video" && !isCoverArt(s.Codec) {
			return true
		}
	}
	return false
}

// HasAudio reports whether the file contains an audio stream.
func (p ProbeInfo) HasAudio() bool {
	for _, s := range p.Streams {
		if s.Type == "audio" {
			return true
		}
	}
	return false
}

// VideoStream returns the first non-cover-art video stream, if any.
func (p ProbeInfo) VideoStream() (StreamInfo, bool) {
	for _, s := range p.Streams {
		if s.Type == "video" && !isCoverArt(s.Codec) {
			return s, true
		}
	}
	return StreamInfo{}, false
}

// Verify runs ffprobe on a file and returns parsed stream information.
func Verify(ctx context.Context, path string) (ProbeInfo, error) {
	if !ProbeAvailable() {
		return ProbeInfo{}, fmt.Errorf("verify: ffprobe binary not found, install ffprobe to enable media verification")
	}

	// Validate path against ffmpeg protocol injection.
	if err := validatePath(path); err != nil {
		return ProbeInfo{}, err
	}

	args := []string{
		"-v", "quiet",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		path,
	}

	output, err := RunProbe(ctx, args...)
	if err != nil {
		return ProbeInfo{}, fmt.Errorf("ffprobe failed: %w", err)
	}

	return parseProbeOutput(output)
}

// VerifyHasStreams checks that a file has the expected stream types.
func VerifyHasStreams(ctx context.Context, path string, expectVideo, expectAudio bool) error {
	info, err := Verify(ctx, path)
	if err != nil {
		return err
	}
	if expectVideo && !info.HasVideo() {
		return fmt.Errorf("expected video stream not found in %s", path)
	}
	if expectAudio && !info.HasAudio() {
		return fmt.Errorf("expected audio stream not found in %s", path)
	}
	return nil
}

// parseProbeOutput parses ffprobe JSON output into ProbeInfo.
func parseProbeOutput(output string) (ProbeInfo, error) {
	var raw struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Index      int    `json:"index"`
			CodecType  string `json:"codec_type"`
			CodecName  string `json:"codec_name"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			BitRate    string `json:"bit_rate"`
			Channels   int    `json:"channels"`
			RFrameRate string `json:"r_frame_rate"`
		} `json:"streams"`
	}

	if err := json.Unmarshal([]byte(output), &raw); err != nil {
		return ProbeInfo{}, fmt.Errorf("parse ffprobe output: %w", err)
	}

	info := ProbeInfo{}
	if raw.Format.Duration != "" {
		fmt.Sscanf(raw.Format.Duration, "%f", &info.Duration)
	}

	for _, s := range raw.Streams {
		stream := StreamInfo{
			Index:     s.Index,
			Type:      s.CodecType,
			Codec:     s.CodecName,
			Width:     s.Width,
			Height:    s.Height,
			Channels:  s.Channels,
			FrameRate: s.RFrameRate,
		}
		if s.BitRate != "" {
			fmt.Sscanf(s.BitRate, "%d", &stream.Bitrate)
		}
		info.Streams = append(info.Streams, stream)
	}

	return info, nil
}

// isCoverArt reports whether a codec is typically used for embedded cover art.
func isCoverArt(codec string) bool {
	switch strings.ToLower(codec) {
	case "mjpeg", "png", "bmp", "gif", "webp":
		return true
	default:
		return false
	}
}
