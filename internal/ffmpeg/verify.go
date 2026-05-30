package ffmpeg

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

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
