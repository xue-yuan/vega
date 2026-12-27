package clicklog

import (
	"context"
	"log"
	"os"
	"strconv"
	"strings"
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

	// syncWrites makes Record insert each click before returning instead of
	// queueing it. See CLICK_LOG_SYNC.
	syncWrites atomic.Bool

	dropped  atomic.Uint64
	inserted atomic.Uint64
	failed   atomic.Uint64

	pendingDeletesMu sync.Mutex
	pendingDeletes   map[int32]struct{}

	// done stops the background loops (ClickHouse deletions, Postgres
	// retention) when the logger shuts down.
	done chan struct{}
)

// syncWriteTimeout bounds a synchronous insert. It sits on the redirect path,
// so a slow database must cost the visitor a little latency, not the redirect.
const syncWriteTimeout = 3 * time.Second

// retentionSweepInterval is how often old Postgres click rows are deleted.
// ClickHouse needs no sweep: its table TTL drops expired parts by itself.
const retentionSweepInterval = time.Hour

func envBool(key string) bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(key)), "true")
}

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
	store := config.AnalyticsStore()
	if !config.AnalyticsEnabled() {
		log.Printf("Warning: analytics store %s unavailable, click logging is disabled", store)
		return
	}

	startOnce.Do(func() {
		done = make(chan struct{})

		if store == config.AnalyticsPostgres {
			retentionDays := config.ClickLogRetentionDays()
			workersWG.Add(1)
			go func() {
				defer workersWG.Done()
				consumeRetention(retentionSweepInterval, done, func() { sweepExpiredPostgres(retentionDays) })
			}()
		}

		if store == config.AnalyticsClickHouse {
			deleteInterval := time.Duration(envInt("CLICK_LOG_DELETE_INTERVAL_SEC", 300)) * time.Second
			pendingDeletesMu.Lock()
			pendingDeletes = map[int32]struct{}{}
			pendingDeletesMu.Unlock()
			workersWG.Add(1)
			go func() {
				defer workersWG.Done()
				consumeDeletions(deleteInterval, done, flushDeletions)
			}()
		}

		// On a serverless host an instance can be frozen or reclaimed as soon as
		// the response is sent, taking anything still queued in memory with it.
		// There each click is written before the redirect returns.
		if envBool("CLICK_LOG_SYNC") {
			syncWrites.Store(true)
			log.Printf("Click logger started (store=%s, synchronous writes)", store)
			return
		}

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

		log.Printf("Click logger started (store=%s queue=%d batch=%d workers=%d flush=%s)",
			store, queueSize, batchSize, workers, flushInterval)
	})
}

func Record(e Event) {
	if syncWrites.Load() {
		write([]Event{e}, syncWriteTimeout)
		return
	}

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
	if queue == nil && done == nil {
		return
	}

	stopOnce.Do(func() {
		syncWrites.Store(false)

		queueMu.Lock()
		stopped = true
		if queue != nil {
			close(queue)
		}
		if done != nil {
			close(done)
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

// ScheduleDeletion queues a link's click rows for removal from ClickHouse.
// Postgres needs nothing here: its click_logs rows go with the link through
// ON DELETE CASCADE.
func ScheduleDeletion(linkID int32) {
	if config.AnalyticsStore() != config.AnalyticsClickHouse || config.CH == nil {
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

// flush writes one batch drained from the queue.
func flush(events []Event) {
	write(events, 30*time.Second)
}

func write(events []Event, timeout time.Duration) {
	if len(events) == 0 || !config.AnalyticsEnabled() {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if config.AnalyticsStore() == config.AnalyticsPostgres {
		writePostgres(ctx, events)
		return
	}
	writeClickHouse(ctx, events)
}

func writeClickHouse(ctx context.Context, events []Event) {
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

// insertPostgresClicks takes the batch as parallel arrays, so one statement
// carries any number of rows. The EXISTS filter drops clicks on a link deleted
// while they sat in the queue; without it the foreign key would reject the
// whole batch over one stale row.
const insertPostgresClicks = `
	INSERT INTO click_logs (link_id, clicked_at, browser, os, referrer, destination, rule, device, country)
	SELECT e.link_id, e.clicked_at, e.browser, e.os, e.referrer, e.destination, e.rule, e.device, e.country
	  FROM unnest($1::int[], $2::timestamptz[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[])
	       AS e(link_id, clicked_at, browser, os, referrer, destination, rule, device, country)
	 WHERE EXISTS (SELECT 1 FROM short_links l WHERE l.id = e.link_id)`

func writePostgres(ctx context.Context, events []Event) {
	n := len(events)
	linkIDs := make([]int32, n)
	clickedAt := make([]time.Time, n)
	browsers, oses, referrers := make([]string, n), make([]string, n), make([]string, n)
	destinations, rules, devices, countries := make([]string, n), make([]string, n), make([]string, n), make([]string, n)

	for i, e := range events {
		linkIDs[i], clickedAt[i] = e.LinkID, e.ClickedAt
		browsers[i], oses[i], referrers[i] = e.Browser, e.OS, e.Referrer
		destinations[i], rules[i], devices[i], countries[i] = e.Destination, e.Rule, e.Device, e.Country
	}

	tag, err := config.DB.Exec(ctx, insertPostgresClicks,
		linkIDs, clickedAt, browsers, oses, referrers, destinations, rules, devices, countries)
	if err != nil {
		failed.Add(uint64(n))
		log.Printf("Failed to insert %d click(s) into Postgres: %v", n, err)
		return
	}

	inserted.Add(uint64(tag.RowsAffected()))
}

func consumeRetention(interval time.Duration, done <-chan struct{}, sweep func()) {
	sweep()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			sweep()
		case <-done:
			return
		}
	}
}

func sweepExpiredPostgres(retentionDays int) {
	if config.DB == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	tag, err := config.DB.Exec(ctx,
		"DELETE FROM click_logs WHERE clicked_at < now() - make_interval(days => $1)", retentionDays)
	if err != nil {
		log.Printf("Failed to delete expired click logs: %v", err)
		return
	}

	if n := tag.RowsAffected(); n > 0 {
		log.Printf("Deleted %d click log row(s) older than %d days", n, retentionDays)
	}
}
