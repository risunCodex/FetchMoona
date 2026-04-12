package twitter

import "testing"

func TestMatch(t *testing.T) {
	if !Match("https://x.com/example/status/123") {
		t.Fatal("expected x url to match")
	}
	if !Match("https://twitter.com/example/status/123") {
		t.Fatal("expected twitter url to match")
	}
	if Match("https://example.com") {
		t.Fatal("expected unsupported url to not match")
	}
}
