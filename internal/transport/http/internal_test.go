package http

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"fetchmoona/internal/accounts"
)

// fakeRuntimeStore implements operatorRuntimeStore for unit tests.
type fakeRuntimeStore struct {
	listTasks func(context.Context, accounts.ListRuntimeTasksInput) (accounts.RuntimeTaskPage, error)
	listEvents func(context.Context, accounts.ListRuntimeEventsInput) (accounts.RuntimeEventPage, error)
	metricsFn func(context.Context) (accounts.RuntimeMetrics, error)
}

func (f *fakeRuntimeStore) ListTasks(ctx context.Context, input accounts.ListRuntimeTasksInput) (accounts.RuntimeTaskPage, error) {
	if f.listTasks != nil {
		return f.listTasks(ctx, input)
	}
	return accounts.RuntimeTaskPage{}, nil
}

func (f *fakeRuntimeStore) ListEvents(ctx context.Context, input accounts.ListRuntimeEventsInput) (accounts.RuntimeEventPage, error) {
	if f.listEvents != nil {
		return f.listEvents(ctx, input)
	}
	return accounts.RuntimeEventPage{}, nil
}

func (f *fakeRuntimeStore) RuntimeMetrics(ctx context.Context) (accounts.RuntimeMetrics, error) {
	if f.metricsFn != nil {
		return f.metricsFn(ctx)
	}
	return accounts.RuntimeMetrics{}, nil
}

// testLogger returns a discard logger for test handlers.
func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError + 1}))
}

func TestOperatorRuntimeMetricsUsesAggregatesNotListTasks(t *testing.T) {
	store := &fakeRuntimeStore{
		metricsFn: func(ctx context.Context) (accounts.RuntimeMetrics, error) {
			return accounts.RuntimeMetrics{
				Total:          1200,
				Active:         5,
				Queued:         2,
				Completed:      1100,
				Failed:         95,
				RecentFailures: 3,
				ByChannel:      map[string]int{"web": 800, "api": 300, "telegram": 100},
				ByOperation:    map[string]int{"extract": 1000, "download": 150, "merge": 50},
			}, nil
		},
	}

	handler := newOperatorRuntimeHandler(store, testLogger())

	req := httptest.NewRequest(http.MethodGet, "/v1/internal/operator/runtime/metrics", nil)
	rec := httptest.NewRecorder()
	handler.metrics(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var envelope Response
	if err := json.NewDecoder(rec.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if !envelope.OK {
		t.Fatalf("envelope.OK = false")
	}

	dataBytes, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatalf("marshal data: %v", err)
	}
	var resp runtimeMetricsResponse
	if err := json.Unmarshal(dataBytes, &resp); err != nil {
		t.Fatalf("decode metrics: %v", err)
	}

	if resp.TotalTasks != 1200 {
		t.Errorf("TotalTasks = %d, want 1200", resp.TotalTasks)
	}
	if resp.ActiveTasks != 5 {
		t.Errorf("ActiveTasks = %d, want 5 (queued+active)", resp.ActiveTasks)
	}
	if resp.CompletedTasks != 1100 {
		t.Errorf("CompletedTasks = %d, want 1100", resp.CompletedTasks)
	}
	if resp.FailedTasks != 95 {
		t.Errorf("FailedTasks = %d, want 95", resp.FailedTasks)
	}
	if resp.RecentFailures != 3 {
		t.Errorf("RecentFailures = %d, want 3", resp.RecentFailures)
	}
	if resp.ByChannel["web"] != 800 {
		t.Errorf("ByChannel[web] = %d, want 800, have %v", resp.ByChannel["web"], resp.ByChannel)
	}
	if resp.ByOperation["extract"] != 1000 {
		t.Errorf("ByOperation[extract] = %d, want 1000, have %v", resp.ByOperation["extract"], resp.ByOperation)
	}
}

func TestOperatorRuntimeMetricsHandlesNilMaps(t *testing.T) {
	store := &fakeRuntimeStore{
		metricsFn: func(ctx context.Context) (accounts.RuntimeMetrics, error) {
			return accounts.RuntimeMetrics{
				Total:          1,
				Active:         1,
				Completed:      0,
				Failed:         0,
				RecentFailures: 0,
				ByChannel:      nil,
				ByOperation:    nil,
			}, nil
		},
	}

	handler := newOperatorRuntimeHandler(store, testLogger())

	req := httptest.NewRequest(http.MethodGet, "/v1/internal/operator/runtime/metrics", nil)
	rec := httptest.NewRecorder()
	handler.metrics(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var envelope Response
	if err := json.NewDecoder(rec.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}

	dataBytes, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatalf("marshal data: %v", err)
	}
	var resp runtimeMetricsResponse
	if err := json.Unmarshal(dataBytes, &resp); err != nil {
		t.Fatalf("decode metrics: %v", err)
	}

	if resp.ByChannel == nil {
		t.Error("ByChannel should be non-nil after metrics handler")
	}
	if resp.ByOperation == nil {
		t.Error("ByOperation should be non-nil after metrics handler")
	}
}

func TestOperatorRuntimeMetricsEmptyStore(t *testing.T) {
	store := &fakeRuntimeStore{
		metricsFn: func(ctx context.Context) (accounts.RuntimeMetrics, error) {
			return accounts.RuntimeMetrics{}, nil
		},
	}

	handler := newOperatorRuntimeHandler(store, testLogger())

	req := httptest.NewRequest(http.MethodGet, "/v1/internal/operator/runtime/metrics", nil)
	rec := httptest.NewRecorder()
	handler.metrics(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var envelope Response
	if err := json.NewDecoder(rec.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}

	dataBytes, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatalf("marshal data: %v", err)
	}
	var resp runtimeMetricsResponse
	if err := json.Unmarshal(dataBytes, &resp); err != nil {
		t.Fatalf("decode metrics: %v", err)
	}

	if resp.TotalTasks != 0 {
		t.Errorf("TotalTasks = %d, want 0", resp.TotalTasks)
	}
}
