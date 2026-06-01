package security

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func init() {
	// Override DNS lookup for deterministic tests
	lookupHost = func(host string) ([]string, error) {
		switch host {
		case "example.com":
			return []string{"93.184.216.34"}, nil
		case "evil.internal":
			return []string{"10.0.0.1"}, nil
		case "private-host.com":
			return []string{"192.168.1.1"}, nil
		case "loopback-host.com":
			return []string{"127.0.0.1"}, nil
		case "link-local-host.com":
			return []string{"169.254.1.1"}, nil
		case "cgnat-host.com":
			return []string{"100.64.0.1"}, nil
		case "metadata-host.com":
			return []string{"169.254.169.254"}, nil
		default:
			return []string{"1.1.1.1"}, nil
		}
	}
}

// --- SSRF Tests ---

func TestValidateURL_AllowsPublicURLs(t *testing.T) {
	assert.NoError(t, ValidateURL("https://example.com/path"))
	assert.NoError(t, ValidateURL("http://example.com:8080/api"))
	assert.NoError(t, ValidateURL("https://safe-domain.org/resource"))
}

func TestValidateURL_BlocksPrivateIPs(t *testing.T) {
	// IP literals
	assert.Error(t, ValidateURL("http://10.0.0.1/admin"))
	assert.Error(t, ValidateURL("http://172.16.0.1/"))
	assert.Error(t, ValidateURL("http://192.168.1.1/"))

	// Hostname resolving to private IP
	assert.Error(t, ValidateURL("http://private-host.com/"))
}

func TestValidateURL_BlocksLoopback(t *testing.T) {
	assert.Error(t, ValidateURL("http://127.0.0.1/"))
	assert.Error(t, ValidateURL("http://127.0.0.2/"))
	assert.Error(t, ValidateURL("http://[::1]/"))

	// Hostname resolving to loopback
	assert.Error(t, ValidateURL("http://loopback-host.com/"))
}

func TestValidateURL_BlocksLinkLocal(t *testing.T) {
	assert.Error(t, ValidateURL("http://169.254.1.1/"))
	assert.Error(t, ValidateURL("http://[fe80::1]/"))

	// Hostname resolving to link-local
	assert.Error(t, ValidateURL("http://link-local-host.com/"))
}

func TestValidateURL_BlocksMetadata(t *testing.T) {
	assert.Error(t, ValidateURL("http://169.254.169.254/latest/meta-data/"))
	assert.Error(t, ValidateURL("http://metadata-host.com/"))
}

func TestValidateURL_BlocksInternalHostnames(t *testing.T) {
	assert.Error(t, ValidateURL("http://localhost/"))
	assert.Error(t, ValidateURL("http://app.localhost/"))
	assert.Error(t, ValidateURL("http://server.local/"))
	assert.Error(t, ValidateURL("http://db.internal/"))
	assert.Error(t, ValidateURL("http://printer.lan/"))
	assert.Error(t, ValidateURL("http://metadata.google.internal/"))
	assert.Error(t, ValidateURL("http://metadata.goog/"))
}

func TestValidateURL_BlocksNonHTTPSchemes(t *testing.T) {
	assert.Error(t, ValidateURL("ftp://example.com/file"))
	assert.Error(t, ValidateURL("file:///etc/passwd"))
	assert.Error(t, ValidateURL("gopher://example.com/"))
	assert.Error(t, ValidateURL("javascript:alert(1)"))
}

func TestValidateURL_BlocksCGNAT(t *testing.T) {
	assert.Error(t, ValidateURL("http://100.64.0.1/"))
	assert.Error(t, ValidateURL("http://100.127.255.254/"))

	// Hostname resolving to CGNAT
	assert.Error(t, ValidateURL("http://cgnat-host.com/"))
}

// --- SafeFilename Tests ---

func TestSafeFilename_Normal(t *testing.T) {
	name, err := SafeFilename("document.pdf")
	assert.NoError(t, err)
	assert.Equal(t, "document.pdf", name)

	name, err = SafeFilename("my-file_v2.tar.gz")
	assert.NoError(t, err)
	assert.Equal(t, "my-file_v2.tar.gz", name)
}

func TestSafeFilename_StripsPaths(t *testing.T) {
	name, err := SafeFilename("/etc/passwd")
	assert.NoError(t, err)
	assert.Equal(t, "passwd", name)

	name, err = SafeFilename("../../secret.txt")
	assert.NoError(t, err)
	assert.Equal(t, "secret.txt", name)

	name, err = SafeFilename(`C:\Windows\System32\cmd.exe`)
	assert.NoError(t, err)
	assert.Equal(t, "cmd.exe", name)
}

func TestSafeFilename_BlocksReservedNames(t *testing.T) {
	_, err := SafeFilename("CON")
	assert.Error(t, err)

	_, err = SafeFilename("con.txt")
	assert.Error(t, err)

	_, err = SafeFilename("NUL")
	assert.Error(t, err)

	_, err = SafeFilename("COM1")
	assert.Error(t, err)

	_, err = SafeFilename("LPT3.log")
	assert.Error(t, err)
}

func TestSafeFilename_LimitsLength(t *testing.T) {
	long := strings.Repeat("a", 300)
	name, err := SafeFilename(long)
	assert.NoError(t, err)
	assert.Len(t, name, 255)
}

func TestSafeFilename_EmptyAfterSanitize(t *testing.T) {
	_, err := SafeFilename("...")
	assert.Error(t, err)

	_, err = SafeFilename("\x01\x02\x03")
	assert.Error(t, err)
}

// --- SafePath Tests ---

func TestSafePath_Normal(t *testing.T) {
	result, err := SafePath("/tmp/downloads", "file.txt")
	assert.NoError(t, err)
	assert.True(t, strings.HasSuffix(result, "file.txt"))
}

func TestSafePath_BlocksTraversal(t *testing.T) {
	// The filename sanitization strips path components, so ../../etc/passwd
	// becomes "passwd" which is safe. But let's test with a direct traversal attempt.
	result, err := SafePath("/tmp/downloads", "../../etc/passwd")
	// SafeFilename strips to "passwd", so this should succeed but stay in base
	assert.NoError(t, err)
	assert.True(t, strings.Contains(result, "passwd"))
	assert.False(t, strings.Contains(result, ".."))
}

// --- SanitizeText Tests ---

func TestSanitizeText_RemovesControlChars(t *testing.T) {
	// Keeps newlines and tabs
	result := SanitizeText("hello\tworld\n")
	assert.Equal(t, "hello\tworld\n", result)

	// Removes null bytes and other control chars
	result = SanitizeText("hello\x00world\x01test\x7f")
	assert.Equal(t, "helloworldtest", result)

	// Preserves normal text
	result = SanitizeText("normal text 123!@#")
	assert.Equal(t, "normal text 123!@#", result)
}

// --- RedactURL Tests ---

func TestRedactURL_RedactsSensitiveParams(t *testing.T) {
	result := RedactURL("https://api.example.com/data?token=secret123&name=test")
	assert.Contains(t, result, "token=%5BREDACTED%5D")
	assert.Contains(t, result, "name=test")
	assert.NotContains(t, result, "secret123")

	result = RedactURL("https://example.com?api_key=abc&password=xyz&page=1")
	assert.NotContains(t, result, "abc")
	assert.NotContains(t, result, "xyz")
	assert.Contains(t, result, "page=1")
}

func TestRedactURL_PreservesNonSensitive(t *testing.T) {
	input := "https://example.com/path?page=1&sort=name&limit=10"
	result := RedactURL(input)
	assert.Equal(t, input, result)
}

// --- SSRF Edge Cases ---

func TestValidateURL_EmptyHostname(t *testing.T) {
	err := ValidateURL("http:///path")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "no hostname")
}

func TestValidateURL_InvalidURL(t *testing.T) {
	err := ValidateURL(":invalid")
	assert.Error(t, err)
}

func TestValidateURL_BroadcastIP(t *testing.T) {
	err := ValidateURL("http://255.255.255.255/test")
	// 255.255.255.255 is NOT in blocked CIDR list
	assert.NoError(t, err, "255.255.255.255 is not a private IP")
}

func TestValidateURL_IPv4MappedIPv6(t *testing.T) {
	// net.ParseIP converts ::ffff:127.0.0.1 to 127.0.0.1
	// but URL hostname "::ffff:127.0.0.1" might be parsed differently.
	// CheckDialAddr handles this at dial time.
	err := CheckDialAddr("tcp", "[::ffff:127.0.0.1]:443")
	assert.Error(t, err, "::ffff:127.0.0.1 should be blocked at dial time")
}

// --- CheckDialAddr ---

func TestCheckDialAddr_BlockPrivate(t *testing.T) {
	addrs := []string{
		"127.0.0.1:443",
		"10.0.0.1:80",
		"192.168.1.1:8080",
		"169.254.169.254:80",
		"100.64.0.1:443",
		"0.0.0.0:80",
	}
	for _, addr := range addrs {
		err := CheckDialAddr("tcp", addr)
		assert.Error(t, err, "dial to %s should be blocked", addr)
	}
}

func TestCheckDialAddr_AllowPublic(t *testing.T) {
	addrs := []string{
		"8.8.8.8:443",
		"1.1.1.1:53",
		"104.16.132.229:80",
	}
	for _, addr := range addrs {
		err := CheckDialAddr("tcp", addr)
		assert.NoError(t, err, "dial to %s should be allowed", addr)
	}
}

func TestCheckDialAddr_NonIP(t *testing.T) {
	err := CheckDialAddr("tcp", "example.com:443")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not a literal IP")
}
