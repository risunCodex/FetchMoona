package media

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestQualityLabel_Video(t *testing.T) {
	assert.Equal(t, "1080p", QualityLabel(1920, 1080, true))
	assert.Equal(t, "720p", QualityLabel(1280, 720, true))
	assert.Equal(t, "480p", QualityLabel(854, 480, true))
	assert.Equal(t, "4K", QualityLabel(3840, 2160, true))
	assert.Equal(t, "360p", QualityLabel(640, 360, true))
	assert.Equal(t, "original", QualityLabel(0, 0, true))
}

func TestQualityLabel_Image(t *testing.T) {
	assert.Equal(t, "1920x1080", QualityLabel(1920, 1080, false))
	assert.Equal(t, "1080x1080", QualityLabel(1080, 1080, false))
	assert.Equal(t, "original", QualityLabel(0, 0, false))
}

func TestQualityFromURL(t *testing.T) {
	assert.Equal(t, "720p", QualityFromURL("https://cdn.com/vid/1280x720/clip.mp4"))
	assert.Equal(t, "1080p", QualityFromURL("https://cdn.com/vid_1080p.mp4"))
	assert.Equal(t, "480p", QualityFromURL("https://cdn.com/vid_480w.mp4"))
	assert.Equal(t, "", QualityFromURL("https://cdn.com/vid.mp4"))
}

func TestParseHeight(t *testing.T) {
	assert.Equal(t, 1080, ParseHeight("1080p"))
	assert.Equal(t, 720, ParseHeight("720"))
	assert.Equal(t, 0, ParseHeight("best"))
	assert.Equal(t, 0, ParseHeight(""))
}

func TestNearestTier(t *testing.T) {
	assert.Equal(t, "1080p", NearestTier(1080))
	assert.Equal(t, "720p", NearestTier(700))
	assert.Equal(t, "480p", NearestTier(500))
	assert.Equal(t, "original", NearestTier(0))
}

func TestIsHD(t *testing.T) {
	assert.True(t, IsHD(720))
	assert.True(t, IsHD(1080))
	assert.False(t, IsHD(480))
	assert.False(t, IsHD(0))
}

func TestDimensions_AspectRatio(t *testing.T) {
	assert.Equal(t, "16:9", Dimensions{1920, 1080}.AspectRatio())
	assert.Equal(t, "9:16", Dimensions{1080, 1920}.AspectRatio())
	assert.Equal(t, "1:1", Dimensions{1080, 1080}.AspectRatio())
	assert.Equal(t, "", Dimensions{0, 0}.AspectRatio())
}

func TestDimensions_Orientation(t *testing.T) {
	assert.True(t, Dimensions{1920, 1080}.IsLandscape())
	assert.False(t, Dimensions{1920, 1080}.IsPortrait())
	assert.True(t, Dimensions{1080, 1920}.IsPortrait())
	assert.False(t, Dimensions{1080, 1920}.IsLandscape())
}
