package ffmpeg

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsCoverArt(t *testing.T) {
	assert.True(t, isCoverArt("mjpeg"))
	assert.True(t, isCoverArt("png"))
	assert.True(t, isCoverArt("bmp"))
	assert.True(t, isCoverArt("gif"))
	assert.True(t, isCoverArt("webp"))
	assert.False(t, isCoverArt("h264"))
	assert.False(t, isCoverArt("aac"))
	assert.False(t, isCoverArt("vp9"))
	assert.False(t, isCoverArt(""))
}

func TestProbeInfo_HasVideo(t *testing.T) {
	info := ProbeInfo{
		Streams: []StreamInfo{
			{Type: "video", Codec: "h264", Width: 1920, Height: 1080},
			{Type: "audio", Codec: "aac"},
		},
	}
	assert.True(t, info.HasVideo())
}

func TestProbeInfo_HasVideo_CoverArtExcluded(t *testing.T) {
	// Only cover art streams should NOT count as video.
	info := ProbeInfo{
		Streams: []StreamInfo{
			{Type: "video", Codec: "mjpeg"},
			{Type: "audio", Codec: "mp3"},
		},
	}
	assert.False(t, info.HasVideo())
}

func TestProbeInfo_HasAudio(t *testing.T) {
	info := ProbeInfo{
		Streams: []StreamInfo{
			{Type: "video", Codec: "h264"},
			{Type: "audio", Codec: "aac"},
		},
	}
	assert.True(t, info.HasAudio())
}

func TestProbeInfo_HasAudio_Empty(t *testing.T) {
	info := ProbeInfo{
		Streams: []StreamInfo{
			{Type: "video", Codec: "h264"},
		},
	}
	assert.False(t, info.HasAudio())
}

func TestProbeInfo_VideoStream(t *testing.T) {
	info := ProbeInfo{
		Streams: []StreamInfo{
			{Type: "video", Codec: "h264", Width: 1920, Height: 1080},
			{Type: "audio", Codec: "aac"},
		},
	}
	stream, ok := info.VideoStream()
	assert.True(t, ok)
	assert.Equal(t, 1920, stream.Width)
	assert.Equal(t, 1080, stream.Height)
	assert.Equal(t, "h264", stream.Codec)
}

func TestProbeInfo_VideoStream_SkipsCoverArt(t *testing.T) {
	info := ProbeInfo{
		Streams: []StreamInfo{
			{Type: "video", Codec: "mjpeg"},
			{Type: "video", Codec: "vp9", Width: 1280, Height: 720},
		},
	}
	stream, ok := info.VideoStream()
	assert.True(t, ok)
	assert.Equal(t, "vp9", stream.Codec)
}

func TestProbeInfo_VideoStream_None(t *testing.T) {
	info := ProbeInfo{
		Streams: []StreamInfo{
			{Type: "audio", Codec: "aac"},
		},
	}
	_, ok := info.VideoStream()
	assert.False(t, ok)
}

func TestProbeInfo_Empty(t *testing.T) {
	info := ProbeInfo{}
	assert.False(t, info.HasVideo())
	assert.False(t, info.HasAudio())
	_, ok := info.VideoStream()
	assert.False(t, ok)
}

// parseProbeOutput edge cases

func TestParseProbeOutput_EmptyJSON(t *testing.T) {
	info, err := parseProbeOutput(`{}`)
	assert.NoError(t, err)
	assert.Len(t, info.Streams, 0)
	assert.Zero(t, info.Duration)
}

func TestParseProbeOutput_MalformedJSON(t *testing.T) {
	_, err := parseProbeOutput(`{not json}`)
	assert.Error(t, err)
}

func TestParseProbeOutput_Full(t *testing.T) {
	output := `{
		"format": {"duration": "120.5"},
		"streams": [
			{
				"index": 0,
				"codec_type": "video",
				"codec_name": "h264",
				"width": 1920,
				"height": 1080,
				"bit_rate": "5000000",
				"r_frame_rate": "30/1"
			},
			{
				"index": 1,
				"codec_type": "audio",
				"codec_name": "aac",
				"bit_rate": "192000",
				"channels": 2
			}
		]
	}`
	info, err := parseProbeOutput(output)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(info.Streams))
	assert.Equal(t, "h264", info.Streams[0].Codec)
	assert.Equal(t, 1920, info.Streams[0].Width)
	assert.Equal(t, 1080, info.Streams[0].Height)
	assert.Equal(t, "aac", info.Streams[1].Codec)
	assert.True(t, info.Duration > 0, "duration should be parsed")
}

func TestParseProbeOutput_EmptyDuration(t *testing.T) {
	output := `{"format": {"duration": ""}, "streams": []}`
	info, err := parseProbeOutput(output)
	assert.NoError(t, err)
	assert.Zero(t, info.Duration)
}

func TestParseProbeOutput_MissingBitRate(t *testing.T) {
	output := `{"format": {}, "streams": [{"index": 0, "codec_type": "video", "codec_name": "h264"}]}`
	info, err := parseProbeOutput(output)
	assert.NoError(t, err)
	assert.Equal(t, int64(0), info.Streams[0].Bitrate)
}
