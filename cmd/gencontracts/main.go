// Command gencontracts generates contracts.gen.json — the single source of truth
// for shared constants between FetchMoona-go and DownAria-nx.
//
// Usage:
//
//	go run ./cmd/gencontracts
//	go generate ./...  (via //go:generate directive)
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
)

// Contracts is the top-level structure written to contracts.gen.json.
type Contracts struct {
	Formats    FormatContracts `json:"formats"`
	Statuses   []string        `json:"statuses"`
	ErrorCodes []string        `json:"error_codes"`
	SSRF       SSRFContracts   `json:"ssrf"`
}

type FormatContracts struct {
	Audio []string `json:"audio"`
	Video []string `json:"video"`
	Merge []string `json:"merge"`
	Image []string `json:"image"`
}

type SSRFContracts struct {
	BlockedCIDRs    []string `json:"blocked_cidrs"`
	BlockedSuffixes []string `json:"blocked_suffixes"`
	BlockedHosts    []string `json:"blocked_hosts"`
}

func main() {
	contracts := Contracts{
		Formats: FormatContracts{
			Audio: []string{"mp3", "m4a", "aac", "opus", "ogg", "flac", "wav"},
			Video: []string{"mp4", "webm", "mkv", "mov"},
			Merge: []string{"mp4", "webm", "mkv", "mov"},
			Image: []string{"jpg", "jpeg", "png", "webp", "gif", "avif"},
		},
		Statuses: []string{
			"queued",
			"downloading",
			"assembling",
			"completed",
			"failed",
			"cancelled",
		},
		ErrorCodes: sortedCodes(),
		SSRF: SSRFContracts{
			BlockedCIDRs: []string{
				"10.0.0.0/8",
				"172.16.0.0/12",
				"192.168.0.0/16",
				"127.0.0.0/8",
				"169.254.0.0/16",
				"100.64.0.0/10",
				"0.0.0.0/8",
				"::1/128",
				"fe80::/10",
				"fc00::/7",
			},
			BlockedSuffixes: []string{".local", ".internal", ".lan", ".localhost"},
			BlockedHosts:    []string{"localhost", "metadata.google.internal", "metadata.goog"},
		},
	}

	data, err := json.MarshalIndent(contracts, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "gencontracts: marshal error: %v\n", err)
		os.Exit(1)
	}

	outPath := "contracts.gen.json"
	if err := os.WriteFile(outPath, append(data, '\n'), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "gencontracts: write error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("gencontracts: wrote %s (%d bytes)\n", outPath, len(data)+1)
}

func sortedCodes() []string {
	codes := []string{
		"bad_request",
		"unauthorized",
		"forbidden",
		"not_found",
		"not_ready",
		"rate_limited",
		"internal_error",
		"download_failed",
		"merge_failed",
		"convert_failed",
		"ffmpeg_unavailable",
		"invalid_audio_url",
		"no_file",
		"file_missing",
		"file_error",
		"payload_too_large",
		"quota_exhausted",
		"insufficient_disk",
		"unsupported_platform",
		"no_media",
		"upstream_error",
		"timeout",
		// Nuxt proxy-only codes (not emitted by Go, but part of the contract)
		"backend_unavailable",
		"auth_failed",
		"invalid_url",
		"csrf_failed",
		"task_forbidden",
	}
	sort.Strings(codes)
	return codes
}
