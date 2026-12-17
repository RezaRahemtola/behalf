package reclaim

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
)

// History is the part of *events.Feed a Loop reads.
type History interface {
	Head(ctx context.Context) (int64, error)
	History(ctx context.Context, pkgPath string, types []string, from, to int64) ([]events.Event, error)
}

// Loop reclaims expired holds every Interval. Its first run searches
// Lookback blocks; later runs search only the blocks since the last one,
// plus the holds that were still open then.
type Loop struct {
	Chain    Chain
	Events   History
	Signer   chain.Signer // pays the Reclaim txs
	Escrow   string
	Interval time.Duration
	Lookback int64
	Max      int // holds reclaimed per run
	// Realm, when set, is the inference agent whose stranded tasks
	// Operator fails (FailStranded).
	Realm    string
	Operator chain.Signer
	Logger   *slog.Logger

	open []string // held holds of earlier runs, oldest first
	next int64    // first height not searched; 0 before the first run
}

// maxBackoff caps the wait after failed runs, in Intervals.
const maxBackoff = 8

// Run sweeps until ctx ends: first after a minute (or Interval if
// shorter), then every Interval; a failed run doubles the wait, up to
// maxBackoff Intervals.
func (l *Loop) Run(ctx context.Context) {
	wait := min(l.Interval, time.Minute)
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		n, err := l.Once(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			wait = min(max(wait, l.Interval)*2, maxBackoff*l.Interval)
			l.Logger.Warn("reclaim", "err", err, "reclaimed", n, "retry", wait)
		default:
			wait = l.Interval
			if n > 0 {
				l.Logger.Info("reclaimed expired holds", "n", n)
			}
		}
	}
}

// Once runs one sweep and returns how many holds it reclaimed; it fails
// when the search fails or any of its txs did.
func (l *Loop) Once(ctx context.Context) (int, error) {
	head, err := l.Events.Head(ctx)
	if err != nil {
		return 0, fmt.Errorf("head: %w", err)
	}
	from := l.next
	if from == 0 {
		from = max(1, head-l.Lookback+1)
	}
	ids := slices.Clone(l.open)
	if from <= head {
		evs, err := l.Events.History(ctx, l.Escrow, HoldEvents, from, head)
		if err != nil {
			return 0, fmt.Errorf("history %d..%d: %w", from, head, err)
		}
		for _, id := range Candidates(evs) {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	res, err := Sweep(ctx, l.Chain, l.Signer, l.Escrow, ids, l.Max, false)
	if err != nil {
		return 0, err
	}
	l.next = head + 1
	byID := make(map[string]Result, len(res))
	for _, r := range res {
		byID[r.ID] = r
	}
	var open []string
	n, failed := 0, 0
	for _, id := range ids {
		r, ok := byID[id]
		switch {
		case r.Action == "reclaimed":
			n++
		case r.Action == "failed":
			failed++
			open = append(open, id)
		case !ok, r.Hold != nil && r.Hold.State == "held":
			open = append(open, id)
		}
	}
	l.open = open
	if l.Realm != "" {
		for _, r := range FailStranded(ctx, l.Chain, l.Operator, l.Realm, res, false) {
			if r.Action == "failed" {
				failed++
			}
		}
	}
	if failed > 0 {
		return n, fmt.Errorf("%d of the run's reads or txs failed", failed)
	}
	return n, nil
}
