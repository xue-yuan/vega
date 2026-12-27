package clicklog

import (
	"context"
	"log"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"vega/config"
)

type Event struct {
	LinkID    int32
	ClickedAt time.Time
	Browser   string
	OS        string
	Referrer  string

	// Which destination was actually served and why. Without these an A/B test
	// records that a link was clicked but never which variant won.
	Destination string
	Rule        string
	Device      string
	Country     string
}

var (
	queueMu   sync.RWMutex
	queue     chan Event
	stopped   bool
	workersWG sync.WaitGroup
	startOnce sync.Once
	stopOnce  sync.Once

	dropped  atomic.Uint64
	inserted atomic.Uint64
	failed   atomic.Uint64

	pendingDeletesMu sync.Mutex
	pendingDeletes   map[int32]struct{}
	deletesDone      chan struct{}
)

func envInt(key string, fallback int) int {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}

	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		log.Printf("Warning: invalid %s=%q, using default %d", key, raw, fallback)
		return fallback
	}

	return value
}

func Start() {
	if config.CH == nil {
		log.Println("Warning: ClickHouse unavailable, click logging is disabled")
		return
	}

	startOnce.Do(func() {
		queueSize := envInt("CLICK_LOG_QUEUE_SIZE", 10000)
		batchSize := envInt("CLICK_LOG_BATCH_SIZE", 500)
		workers := envInt("CLICK_LOG_WORKERS", 2)
		flushInterval := time.Duration(envInt("CLICK_LOG_FLUSH_MS", 1000)) * time.Millisecond

		queue = make(chan Event, queueSize)
		for range workers {
			workersWG.Add(1)
			go func() {
				defer workersWG.Done()
				consume(queue, batchSize, flushInterval, flush)
			}()
		}

		deleteInterval := time.Duration(envInt("CLICK_LOG_DELETE_INTERVAL_SEC", 300)) * time.Second
		pendingDeletes = map[int32]struct{}{}
		deletesDone = make(chan struct{})
		workersWG.Add(1)
		go func() {
			defer workersWG.Done()
			consumeDeletions(deleteInterval, deletesDone, flushDeletions)
		}()

		log.Printf("Click logger started (queue=%d batch=%d workers=%d flush=%s delete_interval=%s)",
			queueSize, batchSize, workers, flushInterval, deleteInterval)
	})
}

func Record(e Event) {
	queueMu.RLock()
	defer queueMu.RUnlock()

	if queue == nil || stopped {
		return
	}

	select {
	case queue <- e:
	default:
		if n := dropped.Add(1); n%1000 == 1 {
			log.Printf("Warning: click log queue full, dropped %d events so far", n)
		}
	}
}

func Stop() {
	if queue == nil {
		return
	}

	stopOnce.Do(func() {
		queueMu.Lock()
		stopped = true
		close(queue)
		if deletesDone != nil {
			close(deletesDone)
		}
		queueMu.Unlock()

		workersWG.Wait()
		log.Printf("Click logger stopped (inserted=%d dropped=%d failed=%d)",
			inserted.Load(), dropped.Load(), failed.Load())
	})
}

func consume(in <-chan Event, batchSize int, flushInterval time.Duration, sink func([]Event)) {
	batch := make([]Event, 0, batchSize)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	for {
		select {
		case e, ok := <-in:
			if !ok {
				sink(batch)
				return
			}

			batch = append(batch, e)
			if len(batch) >= batchSize {
				sink(batch)
				batch = batch[:0]
			}

		case <-ticker.C:
			if len(batch) > 0 {
				sink(batch)
				batch = batch[:0]
			}
		}
	}
}

func ScheduleDeletion(linkID int32) {
	if config.CH == nil {
		return
	}

	pendingDeletesMu.Lock()
	defer pendingDeletesMu.Unlock()

	if pendingDeletes == nil {
		pendingDeletes = map[int32]struct{}{}
	}
	pendingDeletes[linkID] = struct{}{}
}

func takePendingDeletions() []int32 {
	pendingDeletesMu.Lock()
	defer pendingDeletesMu.Unlock()

	if len(pendingDeletes) == 0 {
		return nil
	}

	ids := make([]int32, 0, len(pendingDeletes))
	for id := range pendingDeletes {
		ids = append(ids, id)
	}
	pendingDeletes = map[int32]struct{}{}

	return ids
}

func consumeDeletions(interval time.Duration, done <-chan struct{}, sink func([]int32)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			sink(takePendingDeletions())
		case <-done:
			sink(takePendingDeletions())
			return
		}
	}
}

func flushDeletions(linkIDs []int32) {
	if len(linkIDs) == 0 || config.CH == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if err := config.CH.Exec(ctx, "ALTER TABLE click_logs DELETE WHERE link_id IN (?)", linkIDs); err != nil {
		log.Printf("Failed to delete click logs for %d link(s): %v", len(linkIDs), err)
		return
	}

	log.Printf("Scheduled ClickHouse deletion of click logs for %d link(s)", len(linkIDs))
}

func flush(events []Event) {
	if len(events) == 0 || config.CH == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	batch, err := config.CH.PrepareBatch(ctx, "INSERT INTO click_logs (link_id, clicked_at, browser, os, referrer, destination, rule, device, country)")
	if err != nil {
		failed.Add(uint64(len(events)))
		log.Printf("Failed to prepare ClickHouse batch of %d clicks: %v", len(events), err)
		return
	}

	for _, e := range events {
		if err := batch.Append(e.LinkID, e.ClickedAt, e.Browser, e.OS, e.Referrer, e.Destination, e.Rule, e.Device, e.Country); err != nil {
			failed.Add(1)
			log.Printf("Failed to append click to batch: %v", err)
		}
	}

	if err := batch.Send(); err != nil {
		failed.Add(uint64(len(events)))
		log.Printf("Failed to send ClickHouse batch of %d clicks: %v", len(events), err)
		return
	}

	inserted.Add(uint64(len(events)))
}
