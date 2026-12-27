package clicklog

import (
	"sync"
	"testing"
	"time"
)

type recordingSink struct {
	mu      sync.Mutex
	batches [][]Event
}

func (s *recordingSink) flush(events []Event) {
	if len(events) == 0 {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.batches = append(s.batches, append([]Event(nil), events...))
}

func (s *recordingSink) snapshot() [][]Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]Event(nil), s.batches...)
}

func (s *recordingSink) total() int {
	count := 0
	for _, b := range s.snapshot() {
		count += len(b)
	}
	return count
}

func runConsumer(t *testing.T, in <-chan Event, batchSize int, flushInterval time.Duration, sink *recordingSink) *sync.WaitGroup {
	t.Helper()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		consume(in, batchSize, flushInterval, sink.flush)
	}()

	return &wg
}

func TestConsumerBatchesBySize(t *testing.T) {
	in := make(chan Event, 100)
	sink := &recordingSink{}
	wg := runConsumer(t, in, 10, time.Hour, sink)

	for range 30 {
		in <- Event{LinkID: 1}
	}
	close(in)
	wg.Wait()

	batches := sink.snapshot()
	if len(batches) != 3 {
		t.Fatalf("Expected 3 batches of 10, got %d batches", len(batches))
	}
	for i, b := range batches {
		if len(b) != 10 {
			t.Errorf("batch %d: expected 10 events, got %d", i, len(b))
		}
	}
}

func TestConsumerFlushesPartialBatchOnTick(t *testing.T) {
	in := make(chan Event, 10)
	sink := &recordingSink{}
	wg := runConsumer(t, in, 1000, 20*time.Millisecond, sink)

	in <- Event{LinkID: 7}
	in <- Event{LinkID: 8}

	deadline := time.Now().Add(2 * time.Second)
	for sink.total() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	if got := sink.total(); got != 2 {
		t.Errorf("Expected the partial batch to be flushed on tick, got %d events", got)
	}

	close(in)
	wg.Wait()
}

func TestConsumerFlushesRemainderOnClose(t *testing.T) {
	in := make(chan Event, 10)
	sink := &recordingSink{}
	wg := runConsumer(t, in, 1000, time.Hour, sink)

	for range 5 {
		in <- Event{LinkID: 3}
	}
	close(in)
	wg.Wait()

	if got := sink.total(); got != 5 {
		t.Errorf("Expected 5 events flushed on close, got %d", got)
	}
}

func TestRecordDropsWhenQueueIsFull(t *testing.T) {
	originalQueue := queue
	t.Cleanup(func() { queue = originalQueue })

	queue = make(chan Event, 2)
	before := dropped.Load()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			Record(Event{LinkID: 1})
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Record blocked when the queue was full")
	}

	if len(queue) != 2 {
		t.Errorf("Expected the queue to stay at its bound of 2, got %d", len(queue))
	}
	if got := dropped.Load() - before; got != 98 {
		t.Errorf("Expected 98 dropped events, got %d", got)
	}
}

func TestRecordIsNoOpBeforeStart(t *testing.T) {
	originalQueue := queue
	t.Cleanup(func() { queue = originalQueue })

	queue = nil
	before := dropped.Load()

	Record(Event{LinkID: 1})

	if dropped.Load() != before {
		t.Error("Expected no drops to be counted before Start")
	}
}

func TestRecordAfterStopDoesNotPanic(t *testing.T) {
	originalQueue, originalStopped := queue, stopped
	t.Cleanup(func() { queue, stopped = originalQueue, originalStopped })

	queue = make(chan Event, 1)
	stopped = false

	queueMu.Lock()
	stopped = true
	close(queue)
	queueMu.Unlock()

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Record panicked after the queue was closed: %v", r)
		}
	}()

	for range 10 {
		Record(Event{LinkID: 1})
	}
}

func TestScheduleDeletionDedupes(t *testing.T) {
	pendingDeletesMu.Lock()
	pendingDeletes = map[int32]struct{}{}
	pendingDeletesMu.Unlock()

	pendingDeletesMu.Lock()
	for _, id := range []int32{7, 7, 8, 7, 9} {
		pendingDeletes[id] = struct{}{}
	}
	pendingDeletesMu.Unlock()

	ids := takePendingDeletions()
	if len(ids) != 3 {
		t.Errorf("Expected 3 unique link IDs, got %d (%v)", len(ids), ids)
	}

	if again := takePendingDeletions(); again != nil {
		t.Errorf("Expected the pending set to be drained, got %v", again)
	}
}

func TestConsumeDeletionsFlushesOnShutdown(t *testing.T) {
	pendingDeletesMu.Lock()
	pendingDeletes = map[int32]struct{}{42: {}}
	pendingDeletesMu.Unlock()

	got := make(chan []int32, 4)
	done := make(chan struct{})

	finished := make(chan struct{})
	go func() {
		defer close(finished)
		consumeDeletions(time.Hour, done, func(ids []int32) {
			if len(ids) > 0 {
				got <- ids
			}
		})
	}()

	close(done)
	<-finished

	select {
	case ids := <-got:
		if len(ids) != 1 || ids[0] != 42 {
			t.Errorf("Expected [42] to be flushed on shutdown, got %v", ids)
		}
	default:
		t.Error("Expected pending deletions to be flushed on shutdown")
	}
}

func TestConsumeRetentionSweepsAtStartAndStops(t *testing.T) {
	sweeps := make(chan struct{}, 4)
	done := make(chan struct{})
	finished := make(chan struct{})

	go func() {
		defer close(finished)
		consumeRetention(time.Hour, done, func() { sweeps <- struct{}{} })
	}()

	select {
	case <-sweeps:
	case <-time.After(2 * time.Second):
		t.Fatal("Expected a sweep as soon as the loop starts")
	}

	close(done)
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("Retention loop did not stop when done was closed")
	}
}

func TestSyncRecordWithoutStoreIsNoOp(t *testing.T) {
	syncWrites.Store(true)
	t.Cleanup(func() { syncWrites.Store(false) })

	before := inserted.Load() + failed.Load()
	Record(Event{LinkID: 1})

	if inserted.Load()+failed.Load() != before {
		t.Error("Expected no write attempt without a connected analytics store")
	}
}
