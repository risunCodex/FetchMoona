package probe

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type getterStub struct {
	callCount int
	ranges    []string
}

func (g *getterStub) Get(_ context.Context, _ string, headers map[string]string) (*http.Response, error) {
	g.callCount++
	g.ranges = append(g.ranges, headers["Range"])
	if strings.TrimSpace(headers["Range"]) != "bytes=0-0" {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return &http.Response{
		StatusCode: http.StatusPartialContent,
		Header:     http.Header{"Content-Range": []string{"bytes 0-0/42"}},
		Body:       io.NopCloser(strings.NewReader("x")),
	}, nil
}

type requestRecord struct {
	method string
	rangeH string
}

type doerStub struct {
	requests []requestRecord
}

func (d *doerStub) Do(req *http.Request) (*http.Response, error) {
	d.requests = append(d.requests, requestRecord{method: req.Method, rangeH: req.Header.Get("Range")})
	switch req.Method {
	case http.MethodHead:
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
	case http.MethodGet:
		if req.Header.Get("Range") == "bytes=0-0" {
			return &http.Response{
				StatusCode: http.StatusPartialContent,
				Header:     http.Header{"Content-Range": []string{"bytes 0-0/64"}},
				Body:       io.NopCloser(strings.NewReader("x")),
			}, nil
		}
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func TestSizeWithGetterUsesRangeProbeOnly(t *testing.T) {
	getter := &getterStub{}
	size := SizeWithGetter(context.Background(), getter, "https://cdn.example.com/media.mp4", map[string]string{"Referer": "https://example.com/post"})
	if size != 42 {
		t.Fatalf("size = %d, want 42", size)
	}
	if getter.callCount != 1 {
		t.Fatalf("callCount = %d, want 1", getter.callCount)
	}
	if len(getter.ranges) != 1 || getter.ranges[0] != "bytes=0-0" {
		t.Fatalf("unexpected range probes: %#v", getter.ranges)
	}
}

func TestSizeWithDoerAvoidsFullGetFallback(t *testing.T) {
	doer := &doerStub{}
	size := SizeWithDoer(context.Background(), doer, "https://cdn.example.com/media.mp4", map[string]string{"Referer": "https://example.com/post"})
	if size != 64 {
		t.Fatalf("size = %d, want 64", size)
	}
	if len(doer.requests) != 2 {
		t.Fatalf("requests = %#v", doer.requests)
	}
	if doer.requests[0].method != http.MethodHead {
		t.Fatalf("first request = %#v", doer.requests[0])
	}
	if doer.requests[1].method != http.MethodGet || doer.requests[1].rangeH != "bytes=0-0" {
		t.Fatalf("second request = %#v", doer.requests[1])
	}
}
