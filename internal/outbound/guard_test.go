package outbound

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"testing"
)

type resolverStub struct {
	results []net.IPAddr
	err     error
}

type addrStub struct {
	network string
	value   string
}

func (a addrStub) Network() string { return a.network }
func (a addrStub) String() string  { return a.value }

func (r resolverStub) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return r.results, r.err
}

func TestGuardBlocksPrivateIP(t *testing.T) {
	guard, err := NewGuard(resolverStub{results: []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}}, Options{})
	if err != nil {
		t.Fatalf("NewGuard() error = %v", err)
	}
	if _, err := guard.Validate(context.Background(), "https://example.com"); err == nil {
		t.Fatal("expected validation error for blocked ip")
	}
}

func TestGuardAllowsPublicIP(t *testing.T) {
	guard, err := NewGuard(resolverStub{results: []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}}, Options{})
	if err != nil {
		t.Fatalf("NewGuard() error = %v", err)
	}
	if _, err := guard.Validate(context.Background(), "https://example.com"); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestGuardValidateForPlatformUsesCoreValidation(t *testing.T) {
	guard, err := NewGuard(resolverStub{results: []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}}, Options{})
	if err != nil {
		t.Fatalf("NewGuard() error = %v", err)
	}
	if _, err := guard.ValidateForPlatform(context.Background(), "https://example.com", "twitter"); err != nil {
		t.Fatalf("ValidateForPlatform() error = %v", err)
	}
}

func TestGuardBlocksCloudflareWorkerMirrorHost(t *testing.T) {
	guard, err := NewGuard(resolverStub{results: []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}}, Options{})
	if err != nil {
		t.Fatalf("NewGuard() error = %v", err)
	}
	if _, err := guard.Validate(context.Background(), "https://mirror.workers.dev/video"); err == nil {
		t.Fatal("expected validation error for workers.dev mirror host")
	}
}

func TestHTTPClientCheckRedirectValidatesTarget(t *testing.T) {
	guard, err := NewGuard(resolverStub{results: []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}}, Options{})
	if err != nil {
		t.Fatalf("NewGuard() error = %v", err)
	}
	client := NewHTTPClient(guard, HTTPClientOptions{Client: &http.Client{}})
	req := &http.Request{URL: &url.URL{Scheme: "http", Host: "127.0.0.1:8080"}}
	if err := client.httpClient.CheckRedirect(req, nil); err == nil {
		t.Fatal("expected redirect validation error")
	}
}

func TestIsConnRemoteBlocked(t *testing.T) {
	guard, err := NewGuard(nil, Options{})
	if err != nil {
		t.Fatalf("NewGuard() error = %v", err)
	}

	if !isConnRemoteBlocked(guard, addrStub{network: "tcp", value: "127.0.0.1:8080"}) {
		t.Fatal("expected blocked loopback address")
	}
	if isConnRemoteBlocked(guard, addrStub{network: "tcp", value: "93.184.216.34:443"}) {
		t.Fatal("expected public address to pass")
	}
}
