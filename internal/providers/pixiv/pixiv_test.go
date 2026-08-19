package pixiv

import (
	"testing"
)

func TestPixivCanHandle(t *testing.T) {
	ext := NewExtractor(nil, nil)
	valid := []string{
		"https://www.pixiv.net/artworks/12345678",
		"https://pixiv.net/en/artworks/987654321",
	}
	for _, u := range valid {
		if !ext.CanHandle(u) {
			t.Errorf("CanHandle(%q) = false, want true", u)
		}
	}

	invalid := []string{
		"https://www.pixiv.net/users/12345",
		"https://twitter.com/user/status/123",
	}
	for _, u := range invalid {
		if ext.CanHandle(u) {
			t.Errorf("CanHandle(%q) = true, want false", u)
		}
	}
}
