package media

import "testing"

func TestValidateConvertProbeStreamsAudioOnly(t *testing.T) {
	err := validateConvertProbeStreams(convertProbeResult{Streams: []struct {
		CodecType string `json:"codec_type"`
	}{{CodecType: "audio"}}}, true)
	if err != nil {
		t.Fatalf("validateConvertProbeStreams() error = %v", err)
	}
}

func TestValidateConvertProbeStreamsMissingAudio(t *testing.T) {
	err := validateConvertProbeStreams(convertProbeResult{Streams: []struct {
		CodecType string `json:"codec_type"`
	}{{CodecType: "video"}}}, true)
	if err == nil {
		t.Fatal("expected audio validation error")
	}
}

func TestValidateConvertProbeStreamsMissingVideo(t *testing.T) {
	err := validateConvertProbeStreams(convertProbeResult{Streams: []struct {
		CodecType string `json:"codec_type"`
	}{{CodecType: "audio"}}}, false)
	if err == nil {
		t.Fatal("expected video validation error")
	}
}
