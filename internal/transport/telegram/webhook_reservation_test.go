package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"fetchmoona/internal/accounts"

	"github.com/google/uuid"
)

// stubReserver is a process-local UpdateReserver used to verify that the
// webhook ingress short-circuits duplicates before dispatch and reclaims
// only expired leases.
type stubReserver struct {
	mu       sync.Mutex
	reserved map[int64]accounts.TelegramUpdateReserveOutcome
	reserves int
	completes int
	fails    int
}

func newStubReserver() *stubReserver {
	return &stubReserver{reserved: map[int64]accounts.TelegramUpdateReserveOutcome{}}
}

func (s *stubReserver) ReserveTelegramUpdate(_ context.Context, updateID int64, _ accounts.TelegramUpdateKind, _ string, _ time.Duration) (accounts.TelegramUpdateReserveOutcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reserves++
	if existing, ok := s.reserved[updateID]; ok {
		// Simulate the active-lease replay path exactly the way the
		// real store reports it.
		existing.Replay = true
		s.reserved[updateID] = existing
		return existing, nil
	}
	outcome := accounts.TelegramUpdateReserveOutcome{
		Reserved:    true,
		OperationID: uuid.New(),
		State:       accounts.TelegramUpdateProcessing,
	}
	s.reserved[updateID] = outcome
	return outcome, nil
}

func (s *stubReserver) reservesCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reserves
}

// dispatchingDispatcher records every update it dispatches so the test
// can prove duplicates never reach the dispatch path.
type dispatchingDispatcher struct {
	mu       sync.Mutex
	dispatched []Update
}

func (d *dispatchingDispatcher) DispatchTelegramUpdate(_ context.Context, update Update) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dispatched = append(d.dispatched, update)
	return nil
}

func TestWebhookHandlerShortCircuitsDuplicateUpdateBeforeDispatch(t *testing.T) {
	dispatcher := &dispatchingDispatcher{}
	reserver := newStubReserver()
	handler, err := NewWebhookHandler("this-is-a-test-secret-token-with-enough-bytes", 1024, dispatcher, WithUpdateReserver(reserver, "replica-a", time.Minute))
	if err != nil {
		t.Fatalf("NewWebhookHandler: %v", err)
	}

	body, err := json.Marshal(Update{
		UpdateID: 9001,
		Message:  &Message{Chat: Chat{ID: 7}, From: &User{ID: 7}, Text: "/start"},
	})
	if err != nil {
		t.Fatalf("marshal update: %v", err)
	}

	send := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/webhook/telegram", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(telegramSecretHeader, "this-is-a-test-secret-token-with-enough-bytes")
		handler.ServeHTTP(rec, req)
		return rec
	}

	first := send()
	if first.Code != http.StatusNoContent {
		t.Fatalf("first status = %d, want 204", first.Code)
	}
	second := send()
	if second.Code != http.StatusNoContent {
		t.Fatalf("second status = %d, want 204", second.Code)
	}

	if len(dispatcher.dispatched) != 1 {
		t.Fatalf("dispatched = %d, want exactly 1 (duplicates must short-circuit)", len(dispatcher.dispatched))
	}
	if reserver.reservesCount() != 2 {
		t.Fatalf("reserves = %d, want 2 (one leader, one replay)", reserver.reservesCount())
	}
}

func TestWebhookHandlerDispatchesWhenReserverIsAbsent(t *testing.T) {
	dispatcher := &dispatchingDispatcher{}
	handler, err := NewWebhookHandler("this-is-a-test-secret-token-with-enough-bytes", 1024, dispatcher)
	if err != nil {
		t.Fatalf("NewWebhookHandler: %v", err)
	}

	body, err := json.Marshal(Update{
		UpdateID: 9002,
		Message:  &Message{Chat: Chat{ID: 9}, From: &User{ID: 9}, Text: "/start"},
	})
	if err != nil {
		t.Fatalf("marshal update: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/webhook/telegram", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(telegramSecretHeader, "this-is-a-test-secret-token-with-enough-bytes")
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if len(dispatcher.dispatched) != 1 {
		t.Fatalf("dispatched = %d, want 1 (no reserver means legacy dispatch)", len(dispatcher.dispatched))
	}
}
