package media

import (
	"context"
	"io"
	"strconv"
	"strings"

	"fetchmoona/internal/httpx"
)

// ProbeResult holds metadata from a remote file probe (HEAD/Range).
type ProbeResult struct {
	StatusCode   int
	Size         int64  // content-length in bytes, 0 if unknown
	AcceptRanges bool   // server supports byte-range requests
	ContentType  string // MIME from Content-Type header
	Filename     string // from Content-Disposition if present
}

// ProbeOption configures a probe request.
type ProbeOption func(req *httpx.Request) *httpx.Request

// WithReferer sets a Referer header on probe requests.
func WithReferer(ref string) ProbeOption {
	return func(req *httpx.Request) *httpx.Request {
		return req.Referer(ref)
	}
}

// WithHeader sets a custom header on probe requests.
func WithHeader(key, value string) ProbeOption {
	return func(req *httpx.Request) *httpx.Request {
		return req.Header(key, value)
	}
}

// Probe determines file size and range support using GET Range: bytes=0-0.
// This is more reliable than HEAD — many CDNs block or misreport HEAD responses.
// Only 1 byte is downloaded; body is closed immediately after reading headers.
func Probe(ctx context.Context, client *httpx.Client, url string, opts ...ProbeOption) (ProbeResult, error) {
	result := ProbeResult{}

	req := client.Get(url).Header("Range", "bytes=0-0")
	for _, opt := range opts {
		req = opt(req)
	}
	resp, err := req.Send(ctx)
	if err != nil {
		return result, err
	}
	_, _ = io.CopyN(io.Discard, resp.Body, 1)
	resp.Body.Close()

	result.StatusCode = resp.StatusCode
	result.ContentType = resp.Header.Get("Content-Type")

	// Parse Content-Disposition for filename.
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		result.Filename = parseDisposition(cd)
	}

	switch resp.StatusCode {
	case 206: // Partial Content — server supports Range.
		result.AcceptRanges = true
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			// Format: bytes 0-0/12345
			if i := strings.LastIndexByte(cr, '/'); i >= 0 {
				total := cr[i+1:]
				if total != "*" {
					result.Size, _ = strconv.ParseInt(total, 10, 64)
				}
			}
		}
	case 200: // Server ignored Range — no chunked download possible.
		result.AcceptRanges = false
		if cl := resp.Header.Get("Content-Length"); cl != "" {
			result.Size, _ = strconv.ParseInt(cl, 10, 64)
		}
	default:
		// Accept-Ranges header as hint even on unexpected status.
		result.AcceptRanges = strings.Contains(strings.ToLower(resp.Header.Get("Accept-Ranges")), "bytes")
		if cl := resp.Header.Get("Content-Length"); cl != "" {
			result.Size, _ = strconv.ParseInt(cl, 10, 64)
		}
	}

	return result, nil
}

// parseDisposition extracts filename from Content-Disposition header.
// Supports: filename*=UTF-8”encoded and filename="quoted".
func parseDisposition(header string) string {
	// Try RFC 5987 filename* first
	if i := strings.Index(strings.ToLower(header), "filename*="); i >= 0 {
		value := header[i+10:]
		if q := strings.IndexByte(value, ';'); q >= 0 {
			value = value[:q]
		}
		value = strings.TrimSpace(value)
		// Strip encoding prefix (e.g., UTF-8'')
		if tick := strings.Index(value, "''"); tick >= 0 {
			value = value[tick+2:]
		}
		if decoded := percentDecode(value); decoded != "" {
			return decoded
		}
	}

	// Fallback to filename="..."
	if i := strings.Index(strings.ToLower(header), "filename="); i >= 0 {
		value := header[i+9:]
		if q := strings.IndexByte(value, ';'); q >= 0 {
			value = value[:q]
		}
		value = strings.TrimSpace(value)
		value = strings.Trim(value, `"`)
		if value != "" {
			return value
		}
	}

	return ""
}

// percentDecode decodes %XX sequences in a string.
func percentDecode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			hi := unhex(s[i+1])
			lo := unhex(s[i+2])
			if hi >= 0 && lo >= 0 {
				b.WriteByte(byte(hi<<4 | lo))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c - 'a' + 10)
	case c >= 'A' && c <= 'F':
		return int(c - 'A' + 10)
	default:
		return -1
	}
}
