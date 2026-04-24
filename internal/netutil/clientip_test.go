package netutil

import (
	"net/http"
	"testing"
)

func TestClientIP(t *testing.T) {
	tests := []struct {
		name       string
		forwarded  string
		realIP     string
		remoteAddr string
		want       string
	}{
		{"valid forwarded first", "198.51.100.10, 203.0.113.5", "", "10.0.0.1:1234", "198.51.100.10"},
		{"valid forwarded single", "93.184.216.34", "", "10.0.0.1:1234", "93.184.216.34"},
		{"invalid forwarded falls to real-ip", "not-an-ip", "203.0.113.5", "10.0.0.1:1234", "203.0.113.5"},
		{"invalid forwarded and real-ip falls to remote", "not-an-ip", "also-not-an-ip", "203.0.113.10:9000", "203.0.113.10"},
		{"no headers uses remote addr", "", "", "203.0.113.10:9000", "203.0.113.10"},
		{"remote addr without port", "", "", "203.0.113.10", "203.0.113.10"},
		{"ipv6 forwarded", "2001:db8::1, 2001:db8::2", "", "[::1]:8080", "2001:db8::1"},
		{"empty forwarded skips to real-ip", "", "93.184.216.34", "10.0.0.1:1234", "93.184.216.34"},
		{"nil-safe returns empty", "", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "nil-safe returns empty" {
				if got := ClientIP(nil); got != "" {
					t.Fatalf("ClientIP(nil) = %q, want empty", got)
				}
				return
			}
			req, _ := http.NewRequest(http.MethodGet, "http://example.com", nil)
			if tt.forwarded != "" {
				req.Header.Set("X-Forwarded-For", tt.forwarded)
			}
			if tt.realIP != "" {
				req.Header.Set("X-Real-IP", tt.realIP)
			}
			req.RemoteAddr = tt.remoteAddr
			if got := ClientIP(req); got != tt.want {
				t.Fatalf("ClientIP() = %q, want %q", got, tt.want)
			}
		})
	}
}
