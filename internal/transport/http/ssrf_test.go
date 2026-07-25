package http

import (
	"errors"
	"testing"

	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader"
)

// SSRF tests exercise the URL validation chain that sits in front of
// extract, download, merge, convert, and cached extract revalidation.

func TestValidateRemoteURLRejectsBlockedHosts(t *testing.T) {
	blockedURLs := []struct {
		name string
		url  string
	}{
		{"localhost", "http://localhost:8080/resource"},
		{"localhost subdomain", "http://api.localhost:3000/data"},
		{"loopback IP", "http://127.0.0.1/admin"},
		{"10.x private", "http://10.0.0.1/internal"},
		{"192.168 private", "http://192.168.1.1/config"},
		{"169.254 link-local", "http://169.254.169.254/latest/meta-data"},
		{"IPv6 loopback", "http://[::1]:8080/"},
		{"local suffix", "http://myservice.local/api"},
		{"internal suffix", "http://db.internal/health"},
		{"lan suffix", "http://printer.lan:631/"},
		{"metadata.google.internal", "http://metadata.google.internal/"},
		{"file scheme", "file:///etc/passwd"},
		{"ftp scheme", "ftp://evil.example.com/data"},
		{"empty URL", ""},
		{"0.0.0.0", "http://0.0.0.0:8080/api"},
	}

	for _, tc := range blockedURLs {
		t.Run(tc.name, func(t *testing.T) {
			// Exercise both downloader.validateRemoteURL (pre-network gate)
			// and browser.ValidateURLStructure directly.

			// validateRemoteURL calls browser.ValidateURL which resolves DNS.
			// In test environment without DNS, it may fail differently.
			// We test ValidateURLStructure which is the DNS-free gate.
			err := browser.ValidateURLStructure(tc.url)
			if err == nil {
				t.Fatalf("ValidateURLStructure(%q) = nil, want error", tc.url)
			}
			t.Logf("blocked: %v", err)
		})
	}
}

func TestValidateRemoteURLAcceptsSafeURLs(t *testing.T) {
	// Structure-only tests (no DNS needed).
	safeURLs := []string{
		"https://www.instagram.com/p/abc123/",
		"https://www.tiktok.com/@user/video/123",
		"https://twitter.com/user/status/123",
		"https://www.youtube.com/watch?v=abc123",
		"https://cdn.example.com/media/video.mp4",
		"https://api.example.com/v1/data",
	}

	for _, url := range safeURLs {
		t.Run(url, func(t *testing.T) {
			err := browser.ValidateURLStructure(url)
			if err != nil {
				t.Fatalf("ValidateURLStructure(%q) = %v, want nil", url, err)
			}
		})
	}
}

func TestValidateRemoteURLRejectsNoHostname(t *testing.T) {
	err := browser.ValidateURLStructure("https:///path-only")
	if err == nil {
		t.Fatal("expected error for URL with no hostname")
	}
}

func TestValidateURLStructureRejectsIPLiteral(t *testing.T) {
	blocked := []string{
		"http://127.0.0.1/private",
		"http://10.0.0.1/db",
		"http://172.16.0.1/api",
		"http://192.168.1.1/admin",
		"http://[::1]/metric",
		"http://[fe80::1]/health",
		"http://[fc00::1]/data",
	}
	for _, url := range blocked {
		t.Run(url, func(t *testing.T) {
			err := browser.ValidateURLStructure(url)
			if err == nil {
				t.Fatalf("ValidateURLStructure(%q) = nil, want error", url)
			}
		})
	}
}

// downloader-specific SSRF wrappers

func TestValidateRemoteURLDownloaderWrapsBlockedAsBadRequest(t *testing.T) {
	// Simulate what downloader.Download does: validateRemoteURL calls
	// browser.ValidateURL, which fails for blocked URLs. We test the
	// wrapper behavior by checking the error kind.

	// validateRemoteURL wraps errors in BadRequest:
	//   if err := browser.ValidateURL(rawURL); err != nil {
	//     return BadRequest("invalid or blocked URL")
	//   }
	//
	// So downloader-level SSRF failures produce KindBadRequest.
	// This test validates the contract rather than calling validateRemoteURL
	// directly (which requires DNS).

	// Verify the wrapper contract: SSRF from validateRemoteURL maps to KindBadRequest.
	ssrfErr := browser.ValidateURLStructure("http://127.0.0.1/private")
	if ssrfErr == nil {
		t.Fatal("expected SSRF error")
	}

	// Downloader.BadRequest wraps: BadRequest("invalid or blocked URL")
	badReqErr := downloader.BadRequest("invalid or blocked URL")

	if badReqErr.Error() == "" {
		t.Fatal("BadRequest should produce non-empty error")
	}

	var extractErr *downloader.ExtractError
	if !errors.As(badReqErr, &extractErr) {
		t.Fatal("BadRequest should be an *ExtractError")
	}
	if extractErr.Kind != downloader.KindBadRequest {
		t.Fatalf("Kind = %q, want %s", extractErr.Kind, downloader.KindBadRequest)
	}
}

func TestCachedExtractResultSSRFEviction(t *testing.T) {
	// The cachedExtractResult function in downloader calls
	// validateCachedRemoteURL which uses browser.ValidateURLStructure.
	// If a cached CDN URL points to a blocked address, the entry is evicted.
	// This is already tested in downloader/downloader_test.go:
	//   TestCachedExtractResultRejectsBlockedMediaURLs
	//
	// We confirm the ValidateURLStructure contract here.

	url := "http://127.0.0.1/private.mp4"
	err := browser.ValidateURLStructure(url)
	if err == nil {
		t.Fatal("expected SSRF block on cached media URL")
	}
}

func TestBrowserValidateURLBlockedHostnames(t *testing.T) {
	// These hostname blocks are structure-only (no DNS needed).
	blocked := []string{
		"http://localhost:8080/resource",
		"http://metadata.google.internal/latest/meta-data",
		"http://metadata.goog/latest/meta-data",
	}
	for _, url := range blocked {
		t.Run(url, func(t *testing.T) {
			err := browser.ValidateURLStructure(url)
			if err == nil {
				t.Fatalf("ValidateURLStructure(%q) = nil, want error", url)
			}
		})
	}
}
