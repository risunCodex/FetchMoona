package pinterest

import (
	"testing"
)

func TestPinterestCanHandle(t *testing.T) {
	ext := NewExtractor(nil, nil)
	valid := []string{
		"https://www.pinterest.com/pin/123456789/",
		"https://pin.it/abc123",
		"https://pinterest.co.uk/pin/987654321/",
	}
	for _, u := range valid {
		if !ext.CanHandle(u) {
			t.Errorf("CanHandle(%q) = false, want true", u)
		}
	}

	invalid := []string{
		"https://example.com/pin/123",
		"https://instagram.com/p/abc",
	}
	for _, u := range invalid {
		if ext.CanHandle(u) {
			t.Errorf("CanHandle(%q) = true, want false", u)
		}
	}
}
