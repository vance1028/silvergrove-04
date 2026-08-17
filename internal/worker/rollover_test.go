package worker

import (
	"errors"
	"sync"
	"testing"
	"time"

	"freightcoord/internal/domain"
)

// flakyProcessor fails the first failCount calls then succeeds.
type flakyProcessor struct {
	mu        sync.Mutex
	failCount int
	calls     int
	succeeded bool
}

func (m *flakyProcessor) ProcessRollover(voyageID, reason, actor string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if m.calls <= m.failCount {
		return errors.New("transient connection error")
	}
	m.succeeded = true
	return nil
}

// terminalProcessor always returns ErrInvalidTransition (already applied).
type terminalProcessor struct {
	mu    sync.Mutex
	calls int
}

func (m *terminalProcessor) ProcessRollover(voyageID, reason, actor string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	return domain.ErrInvalidTransition
}

func waitProcessed(t *testing.T, w *Worker, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		processed, _, _ := w.Stats()
		if processed > 0 {
			return
		}
		select {
		case <-deadline:
			t.Fatal("worker did not process within timeout")
		default:
			time.Sleep(2 * time.Millisecond)
		}
	}
}

func TestWorker_RetryUntilSuccess(t *testing.T) {
	mock := &flakyProcessor{failCount: 2}
	w := New(mock, Options{MaxRetries: 3, BaseBackoff: 5 * time.Millisecond, QueueSize: 4})
	w.Start()

	if err := w.Submit(RolloverEvent{VoyageID: "V1", Reason: "rolled", Actor: "test"}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	waitProcessed(t, w, 3*time.Second)
	w.Stop()

	mock.mu.Lock()
	defer mock.mu.Unlock()
	if !mock.succeeded {
		t.Fatal("processor should have succeeded after retries")
	}
	if mock.calls != 3 {
		t.Fatalf("calls = %d, want 3 (2 failures + 1 success)", mock.calls)
	}
	processed, retried, failed := w.Stats()
	if processed != 1 || retried != 2 || failed != 0 {
		t.Fatalf("stats = processed=%d retried=%d failed=%d, want 1/2/0", processed, retried, failed)
	}
}

func TestWorker_TerminalStateNoRetry(t *testing.T) {
	mock := &terminalProcessor{}
	w := New(mock, Options{MaxRetries: 3, BaseBackoff: 5 * time.Millisecond, QueueSize: 4})
	w.Start()

	w.Submit(RolloverEvent{VoyageID: "V2", Reason: "rolled", Actor: "test"})
	waitProcessed(t, w, 3*time.Second)
	w.Stop()

	mock.mu.Lock()
	defer mock.mu.Unlock()
	if mock.calls != 1 {
		t.Fatalf("calls = %d, want 1 (terminal state must not retry)", mock.calls)
	}
	processed, retried, failed := w.Stats()
	if processed != 1 || retried != 0 || failed != 0 {
		t.Fatalf("stats = processed=%d retried=%d failed=%d, want 1/0/0", processed, retried, failed)
	}
}

func TestWorker_QueueFull(t *testing.T) {
	mock := &flakyProcessor{failCount: 100} // never succeeds, keeps worker busy
	w := New(mock, Options{MaxRetries: 1, BaseBackoff: 50 * time.Millisecond, QueueSize: 2})
	w.Start()
	defer w.Stop()

	// Fill the queue (the worker is busy on the first event).
	w.Submit(RolloverEvent{VoyageID: "V3", Reason: "rolled", Actor: "test"})
	w.Submit(RolloverEvent{VoyageID: "V4", Reason: "rolled", Actor: "test"})
	err := w.Submit(RolloverEvent{VoyageID: "V5", Reason: "rolled", Actor: "test"})
	if err == nil {
		t.Fatal("expected queue full error on third submit")
	}
}

func TestWorker_GracefulShutdown(t *testing.T) {
	mock := &flakyProcessor{}
	w := New(mock, Options{MaxRetries: 1, BaseBackoff: 5 * time.Millisecond, QueueSize: 4})
	w.Start()
	w.Submit(RolloverEvent{VoyageID: "V6", Reason: "rolled", Actor: "test"})
	time.Sleep(50 * time.Millisecond)
	w.Stop()

	select {
	case <-w.Done():
	default:
		t.Fatal("Done channel should be closed after Stop")
	}
}
