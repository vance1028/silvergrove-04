package worker

import (
	"errors"
	"log"
	"sync"
	"time"

	"freightcoord/internal/domain"
)

// RolloverEvent is queued when a voyage is flagged for rollover or port-skip.
type RolloverEvent struct {
	VoyageID string
	Reason   string
	Actor    string
}

// RolloverProcessor abstracts the rollover action so the worker can be tested
// with a fault-injecting double. The service.Coordinator implements this.
type RolloverProcessor interface {
	ProcessRollover(voyageID, reason, actor string) error
}

// Options configures the retry behaviour of the rollover worker.
type Options struct {
	MaxRetries  int
	BaseBackoff time.Duration
	QueueSize   int
}

// DefaultOptions returns sensible production defaults.
func DefaultOptions() Options {
	return Options{MaxRetries: 3, BaseBackoff: 200 * time.Millisecond, QueueSize: 64}
}

// Worker consumes rollover events from a buffered channel and processes them with
// bounded exponential-backoff retries. It supports graceful shutdown.
type Worker struct {
	proc  RolloverProcessor
	queue chan RolloverEvent
	opts  Options
	stop  chan struct{}
	done  chan struct{}
	wg    sync.WaitGroup

	mu        sync.Mutex
	processed int
	failed    int
	retried   int
}

// New creates a rollover worker.
func New(proc RolloverProcessor, opts Options) *Worker {
	if opts.QueueSize <= 0 {
		opts.QueueSize = 64
	}
	if opts.MaxRetries < 0 {
		opts.MaxRetries = 0
	}
	if opts.BaseBackoff <= 0 {
		opts.BaseBackoff = 200 * time.Millisecond
	}
	return &Worker{
		proc:  proc,
		queue: make(chan RolloverEvent, opts.QueueSize),
		opts:  opts,
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
}

// Submit enqueues a rollover event. Returns an error if the queue is full.
func (w *Worker) Submit(ev RolloverEvent) error {
	select {
	case w.queue <- ev:
		return nil
	default:
		return errors.New("rollover queue is full")
	}
}

// Start launches the background processing goroutine.
func (w *Worker) Start() {
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		defer close(w.done)
		for {
			select {
			case ev := <-w.queue:
				w.processWithRetry(ev)
			case <-w.stop:
				return
			}
		}
	}()
}

// Stop signals the worker to shut down and waits for in-flight work to finish.
func (w *Worker) Stop() {
	close(w.stop)
	w.wg.Wait()
}

// Done returns a channel that closes when the worker has fully stopped.
func (w *Worker) Done() <-chan struct{} { return w.done }

func (w *Worker) processWithRetry(ev RolloverEvent) {
	backoff := w.opts.BaseBackoff
	var lastErr error
	for attempt := 0; attempt <= w.opts.MaxRetries; attempt++ {
		err := w.proc.ProcessRollover(ev.VoyageID, ev.Reason, ev.Actor)
		if err == nil {
			w.mu.Lock()
			w.processed++
			w.mu.Unlock()
			log.Printf("worker: rollover %s reason=%s processed", ev.VoyageID, ev.Reason)
			return
		}
		lastErr = err
		// Terminal states should not be retried.
		if errors.Is(err, domain.ErrInvalidTransition) {
			w.mu.Lock()
			w.processed++
			w.mu.Unlock()
			log.Printf("worker: rollover %s already applied, skipping", ev.VoyageID)
			return
		}
		if attempt < w.opts.MaxRetries {
			w.mu.Lock()
			w.retried++
			w.mu.Unlock()
			log.Printf("worker: rollover %s attempt %d failed: %v, retrying in %s", ev.VoyageID, attempt+1, err, backoff)
			time.Sleep(backoff)
			backoff *= 2
		}
	}
	w.mu.Lock()
	w.failed++
	w.mu.Unlock()
	log.Printf("worker: rollover %s exhausted retries: %v", ev.VoyageID, lastErr)
}

// Stats returns a snapshot of worker processing counters.
func (w *Worker) Stats() (processed, retried, failed int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.processed, w.retried, w.failed
}
