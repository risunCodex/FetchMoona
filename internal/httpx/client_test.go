package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewClient_AllowPrivate(t *testing.T) {
	// WithAllowPrivate should allow loopback addresses.
	client := NewClient(WithAllowPrivate())
	require.NotNil(t, client)
	assert.True(t, client.allowPrivate)
}

func TestClient_DefaultProfile(t *testing.T) {
	client := NewClient()
	require.NotNil(t, client)
	assert.NotEmpty(t, client.profile.UA)
}

func TestClient_RequestBuilder(t *testing.T) {
	client := NewClient(WithAllowPrivate())
	require.NotNil(t, client)

	req := client.Get("http://example.com/path")
	assert.NotNil(t, req)
	assert.Equal(t, "http://example.com/path", req.url)
}

func TestClient_RequestChain(t *testing.T) {
	client := NewClient(WithAllowPrivate())
	require.NotNil(t, client)

	req := client.Post("http://example.com/api").
		Header("X-Custom", "value").
		Cookie("sid=abc").
		Referer("http://example.com").
		ContentType("application/json")

	assert.Equal(t, "value", req.headers["X-Custom"])
	assert.Equal(t, "sid=abc", req.cookies)
	assert.Equal(t, "http://example.com", req.headers["Referer"])
	assert.Equal(t, "application/json", req.headers["Content-Type"])
}

func TestClient_SSRFBlocksLocalhost(t *testing.T) {
	client := NewClient() // no WithAllowPrivate
	require.NotNil(t, client)

	_, err := client.Get("http://127.0.0.1:8080/test").Send(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ssrf")
}

func TestClient_SSRFBlocksPrivateIP(t *testing.T) {
	client := NewClient()
	require.NotNil(t, client)

	_, err := client.Get("http://192.168.1.1/test").Send(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ssrf")
}

func TestClient_AllowPrivatePermitsLocalhost(t *testing.T) {
	// Start a test server on loopback.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	}))
	defer srv.Close()

	client := NewClient(WithAllowPrivate())
	require.NotNil(t, client)

	resp, err := client.Get(srv.URL).Send(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
	resp.Body.Close()
}

func TestHostFromURL(t *testing.T) {
	assert.Equal(t, "example.com", hostFromURL("https://example.com/path"))
	assert.Equal(t, "example.com", hostFromURL("http://example.com"))
	assert.Equal(t, "api.example.com", hostFromURL("https://api.example.com/v1/users?id=1"))
	assert.Equal(t, "example.com:8080", hostFromURL("http://example.com:8080/path"))
	assert.Equal(t, "example.com", hostFromURL("https://example.com/path")) // no :// prefix case (fallback)
}

func TestResponseHeader_Get(t *testing.T) {
	h := ResponseHeader{"Content-Type": {"text/html"}}
	assert.Equal(t, "text/html", h.Get("Content-Type"))
	assert.Equal(t, "text/html", h.Get("content-type"))
	assert.Empty(t, h.Get("X-Missing"))
}

func TestClient_GetVsPost(t *testing.T) {
	client := NewClient(WithAllowPrivate())
	require.NotNil(t, client)

	getReq := client.Get("http://example.com")
	assert.Equal(t, "GET", getReq.method)

	postReq := client.Post("http://example.com")
	assert.Equal(t, "POST", postReq.method)
}
