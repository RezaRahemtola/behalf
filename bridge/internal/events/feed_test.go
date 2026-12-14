package events

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// Subscriptions of several realms share one WebSocket, and each still gets
// its own events once.
func TestSubscriptionsShareOneUpstream(t *testing.T) {
	c := &fakeChain{}
	for i := 0; i < 5; i++ {
		c.produce()
	}
	idx := newFakeIndexer(t, c)
	f := testFeed(t, idx.url(), c, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var cols []*collector
	for range 5 {
		ch, err := f.Subscribe(ctx, pkgA, []string{"Want"})
		if err != nil {
			t.Fatal(err)
		}
		cols = append(cols, collect(ch))
	}
	other, err := f.Subscribe(ctx, "gno.land/r/test/b", nil)
	if err != nil {
		t.Fatal(err)
	}
	colB := collect(other)
	stop := producer(c)
	waitFor(t, "live events", func() bool { return cols[4].n() >= 15 })
	stop()
	want := c.want(1)
	for _, col := range cols {
		waitFor(t, "all events", func() bool { return col.n() >= len(want) })
	}
	time.Sleep(50 * time.Millisecond)
	for _, col := range cols {
		col.check(t, want)
	}
	if colB.n() == 0 {
		t.Fatal("other realm's subscription got nothing")
	}
	colB.mu.Lock()
	for _, e := range colB.order {
		if e.PkgPath != "gno.land/r/test/b" {
			t.Errorf("foreign event %+v", e)
		}
	}
	colB.mu.Unlock()
	if ws, _ := idx.counts(); ws != 1 {
		t.Fatalf("%d WebSocket connections for 6 subscriptions", ws)
	}
	if c.reads != 0 {
		t.Fatalf("%d RPC block reads with the indexer up", c.reads)
	}
}

// The upstream stops with the last subscription and a later one starts it
// again.
func TestUpstreamStopsWithLastSubscription(t *testing.T) {
	c := &fakeChain{}
	c.produce()
	f := testFeed(t, "", c, 0)
	ctx, cancel := context.WithCancel(context.Background())
	ch, _ := f.Subscribe(ctx, pkgA, nil)
	ch2, _ := f.Subscribe(ctx, pkgA, nil)
	cancel()
	for range ch {
	}
	for range ch2 {
	}
	waitFor(t, "hub stopped", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.hub == nil
	})
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	ch, err := f.Subscribe(ctx, pkgA, []string{"Want"})
	if err != nil {
		t.Fatal(err)
	}
	col := collect(ch)
	for range 6 {
		c.produce()
	}
	waitFor(t, "events after restart", func() bool { return col.n() == 2 })
}

// With the WebSocket silent the poll reads the indexer's GraphQL, not node
// blocks.
func TestPollPrefersIndexerQueries(t *testing.T) {
	c := &fakeChain{}
	for i := 0; i < 3; i++ {
		c.produce()
	}
	idx := newFakeIndexer(t, c)
	idx.set(false, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := testFeed(t, idx.url(), c, 1).Subscribe(ctx, pkgA, []string{"Want"})
	if err != nil {
		t.Fatal(err)
	}
	col := collect(ch)
	for range 30 {
		c.produce()
	}
	want := c.want(1)
	waitFor(t, "polled events", func() bool { return col.n() >= len(want) })
	col.check(t, want)
	if c.reads != 0 {
		t.Fatalf("%d RPC block reads while the indexer answers queries", c.reads)
	}
}

type throttled struct{ wait time.Duration }

func (e throttled) Error() string             { return "429" }
func (e throttled) RetryAfter() time.Duration { return e.wait }

// limitedChain answers every head read with a 429.
type limitedChain struct {
	fakeChain
	mu    sync.Mutex
	heads []time.Time
}

func (c *limitedChain) Head(context.Context) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.heads = append(c.heads, time.Now())
	if len(c.heads) == 1 {
		return 1, nil
	}
	return 0, throttled{150 * time.Millisecond}
}

// A rate-limited poll waits out the Retry-After instead of its interval.
func TestPollBacksOffOn429(t *testing.T) {
	c := &limitedChain{}
	f, _ := New(Config{Blocks: c, PollInterval: time.Millisecond, MaxBackoff: 400 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := f.Subscribe(ctx, pkgA, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	c.mu.Lock()
	heads := append([]time.Time(nil), c.heads...)
	c.mu.Unlock()
	// 1ms polls would read ~1000 times; backoff of >=150ms doubling to
	// 400ms allows a handful.
	if len(heads) > 8 {
		t.Fatalf("%d head reads in 1s while rate limited", len(heads))
	}
	for i := 2; i < len(heads); i++ {
		if d := heads[i].Sub(heads[i-1]); d < 140*time.Millisecond {
			t.Fatalf("retry %d after %s, before Retry-After", i, d)
		}
	}
}

func TestBackoff(t *testing.T) {
	b := backoff{base: time.Second, max: 8 * time.Second}
	plain := errors.New("x")
	for i, want := range []time.Duration{1, 2, 4, 8, 8} {
		d := b.next(plain)
		lo, hi := want*time.Second, min(want*time.Second*6/5, 8*time.Second)
		if d < lo || d > hi {
			t.Fatalf("attempt %d: %s not in [%s, %s]", i, d, lo, hi)
		}
	}
	b.reset()
	if d := b.next(plain); d < time.Second || d > 1200*time.Millisecond {
		t.Fatalf("after reset: %s", d)
	}
	b.reset()
	// A 429 waits its Retry-After, at least minThrottle, capped at max.
	if d := b.next(throttled{0}); d < minThrottle {
		t.Fatalf("429 without Retry-After: %s", d)
	}
	b.reset()
	if d := b.next(throttled{7 * time.Second}); d < 7*time.Second || d > 8*time.Second {
		t.Fatalf("Retry-After 7s: %s", d)
	}
	b.reset()
	if d := b.next(&RateLimitedError{Wait: time.Hour}); d != 8*time.Second {
		t.Fatalf("Retry-After over max: %s", d)
	}
}
