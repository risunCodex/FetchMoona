package threads

import (
	"testing"
)

func TestThreadsCanHandle(t *testing.T) {
	ext := NewExtractor(nil, nil)
	valid := []string{
		"https://www.threads.net/@user/post/C1234567890",
		"https://threads.com/@user/post/C0987654321",
	}
	for _, u := range valid {
		if !ext.CanHandle(u) {
			t.Errorf("CanHandle(%q) = false, want true", u)
		}
	}

	invalid := []string{
		"https://instagram.com/p/123",
		"https://twitter.com/user/status/123",
	}
	for _, u := range invalid {
		if ext.CanHandle(u) {
			t.Errorf("CanHandle(%q) = true, want false", u)
		}
	}
}
