package events

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"
)

const (
	// resumeMargin is how many blocks before the last WebSocket block
	// heartbeat a poll resumes from at the latest: the tx and block
	// subscriptions run independently, so the tx stream may trail the
	// heartbeat. Rescanned events are deduped, so a wide margin is cheap.
	resumeMargin = 20
	// keepBlocks bounds how far behind the heartbeat emitted keys are kept
	// while streaming (never past the last streamed tx); it must exceed
	// resumeMargin.
	keepBlocks = 100
	// rpcBatch is how many blocks one RPC poll request covers.
	rpcBatch = 20
	// freshFor is how long the hub's heights stand in for Head and
	// IndexedHeight network reads.
	freshFor = time.Minute
)

// hub is a Feed's single upstream: it follows every event of the chain and
// hands each to the subscriptions it matches.
type hub struct {
	f      *Feed
	cfg    Config
	log    *slog.Logger
	cancel context.CancelFunc

	// Owned by run.
	seen  map[string]int64 // emitted keys at heights >= floor
	floor int64            // sources re-scan at most back to floor
	next  int64            // first height not yet fully scanned by polling
	// pollAfter holds polls back after failures, across reconnect attempts.
	pollAfter time.Time
	pollBO    backoff

	mu      sync.Mutex
	subs    map[*sub]bool
	pos     int64 // every event up to pos was handed out or is not wanted
	indexed int64 // last height the indexer reported in full
	posAt   time.Time
	indexAt time.Time
}

func newHub(f *Feed, start int64, cancel context.CancelFunc) *hub {
	return &hub{
		f: f, cfg: f.cfg, log: f.cfg.Logger, cancel: cancel,
		seen: map[string]int64{}, next: start, pos: start - 1,
		pollBO: backoff{base: f.cfg.PollInterval, max: f.cfg.MaxBackoff},
		subs:   map[*sub]bool{},
	}
}

func (h *hub) add(m matcher) *sub {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := &sub{match: m, from: h.pos + 1, out: make(chan Event, 64), wake: make(chan struct{}, 1)}
	h.subs[s] = true
	return s
}

// remove drops s and returns how many subscriptions remain.
func (h *hub) remove(s *sub) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, s)
	return len(h.subs)
}

// advance records that nothing up to height is left to hand out.
func (h *hub) advance(height int64) {
	h.mu.Lock()
	if height > h.pos {
		h.pos = height
	}
	h.posAt = time.Now()
	h.mu.Unlock()
}

// sawIndexed records a height the indexer serves in full.
func (h *hub) sawIndexed(height int64) {
	h.mu.Lock()
	if height > h.indexed {
		h.indexed = height
	}
	h.indexAt = time.Now()
	h.mu.Unlock()
	h.advance(height)
}

// heights returns the hub's head and indexed height when recent (0 when not).
func (h *hub) heights() (head, indexed int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if now.Sub(h.posAt) < freshFor {
		head = h.pos
	}
	if now.Sub(h.indexAt) < freshFor {
		indexed = h.indexed
	}
	return max(head, indexed), indexed
}

func (h *hub) run(ctx context.Context) {
	reconnect := backoff{base: h.cfg.RetryInterval, max: h.cfg.MaxBackoff}
	for ctx.Err() == nil {
		if h.cfg.IndexerWS == "" {
			h.pollUntil(ctx, time.Time{})
			return
		}
		live, err := h.stream(ctx)
		if ctx.Err() != nil {
			return
		}
		if live {
			reconnect.reset()
		}
		wait := reconnect.next(err)
		h.log.Warn("indexer stream down, polling", "err", err, "from", h.next, "reconnect_in", wait.Round(time.Millisecond))
		h.pollUntil(ctx, time.Now().Add(wait))
	}
}

// pollUntil polls until deadline (forever when zero), failed polls backing
// off.
func (h *hub) pollUntil(ctx context.Context, deadline time.Time) {
	for {
		if now := time.Now(); !now.Before(h.pollAfter) {
			wait := h.cfg.PollInterval
			if err := h.pollOnce(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				wait = h.pollBO.next(err)
				h.log.Warn("poll", "err", err, "at", h.next, "retry_in", wait.Round(time.Millisecond))
			} else {
				h.pollBO.reset()
			}
			h.pollAfter = time.Now().Add(wait)
		}
		until := h.pollAfter
		if !deadline.IsZero() {
			if !time.Now().Before(deadline) {
				return
			}
			until = minTime(until, deadline)
		}
		t := time.NewTimer(time.Until(until))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// pollOnce scans h.next up to the indexer's height through its GraphQL, or
// up to the node head over RPC when the indexer cannot be queried.
func (h *hub) pollOnce(ctx context.Context) error {
	if h.cfg.IndexerWS != "" {
		ierr := h.fillIndexed(ctx, 0)
		if ierr == nil {
			return nil
		}
		if err := h.pollRPC(ctx); err != nil {
			return fmt.Errorf("indexer: %w; rpc: %w", ierr, err)
		}
		return nil
	}
	return h.pollRPC(ctx)
}

// fillIndexed hands out the events of h.next..to (the indexer's height when
// to is 0) from the indexer's GraphQL.
func (h *hub) fillIndexed(ctx context.Context, to int64) error {
	if to == 0 {
		var err error
		if to, err = h.f.queryIndexedHeight(ctx); err != nil {
			return err
		}
	}
	h.sawIndexed(to)
	if h.next > to {
		return nil
	}
	evs, err := indexerHistory(ctx, h.f.hc, httpURL(h.cfg.IndexerWS), matcher{}, h.next, to)
	if err != nil {
		return err
	}
	for _, e := range evs {
		h.emit(e)
	}
	h.next = to + 1
	h.prune(to)
	return nil
}

func (h *hub) pollRPC(ctx context.Context) error {
	head, err := h.cfg.Blocks.Head(ctx)
	if err != nil {
		return err
	}
	h.f.head.set(head)
	if err := h.scanTo(ctx, head); err != nil {
		return err
	}
	h.advance(head)
	return nil
}

// scanTo reads node blocks h.next..head.
func (h *hub) scanTo(ctx context.Context, head int64) error {
	for h.next <= head {
		end := min(head, h.next+rpcBatch-1)
		evs, err := blockEvents(ctx, h.cfg.Blocks, h.next, end)
		if err != nil {
			return fmt.Errorf("height %d: %w", h.next, err)
		}
		for _, e := range evs {
			h.emit(e)
		}
		h.next = end + 1
		h.advance(end)
	}
	h.prune(h.next - 1)
	return nil
}

// emit hands e to the subscriptions it matches unless already emitted.
func (h *hub) emit(e Event) {
	if e.Height < h.floor {
		return
	}
	k := e.Key()
	if _, dup := h.seen[k]; dup {
		return
	}
	h.seen[k] = e.Height
	h.mu.Lock()
	for s := range h.subs {
		if e.Height >= s.from && s.match.ok(e.PkgPath, e.Type) {
			s.push(e)
		}
	}
	if e.Height > h.pos {
		h.pos = e.Height
	}
	h.mu.Unlock()
}

func (h *hub) prune(floor int64) {
	if floor <= h.floor {
		return
	}
	h.floor = floor
	for k, ht := range h.seen {
		if ht < floor {
			delete(h.seen, k)
		}
	}
}

// backoff is a capped exponential delay with jitter; a rate-limited error
// waits at least its RetryAfter and minThrottle.
type backoff struct {
	base, max, cur time.Duration
}

const minThrottle = 5 * time.Second

// retryAfterer is an error that names how long to hold off (an HTTP 429).
type retryAfterer interface{ RetryAfter() time.Duration }

func (b *backoff) next(err error) time.Duration {
	if b.cur == 0 {
		b.cur = b.base
	} else {
		b.cur = min(2*b.cur, b.max)
	}
	var ra retryAfterer
	if errors.As(err, &ra) {
		b.cur = min(max(b.cur, ra.RetryAfter(), minThrottle), b.max)
	}
	return min(b.cur+rand.N(b.cur/5+1), b.max)
}

func (b *backoff) reset() { b.cur = 0 }
