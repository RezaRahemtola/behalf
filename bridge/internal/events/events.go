// Package events streams a realm's gno events from the tx-indexer's
// getTransactions subscription, falling back to polling node blocks over RPC
// while the indexer WebSocket is down.
package events

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"
)

// Event is one gno event (chain.Emit) of a successful tx.
type Event struct {
	Type    string
	PkgPath string
	Attrs   map[string]string
	TxHash  string // base64, as the indexer reports it
	Height  int64
	TxIndex int // tx position in its block
	Index   int // event position in its tx's events (all kinds counted)
}

// Key identifies an event across sources: (tx hash, event index).
func (e Event) Key() string { return e.TxHash + "#" + strconv.Itoa(e.Index) }

// Config configures a Feed.
type Config struct {
	// IndexerWS is the indexer GraphQL endpoint, e.g.
	// "ws://127.0.0.1:8546/graphql/query". Empty means poll only.
	IndexerWS string
	// Blocks reads node blocks for backfill and the poll fallback.
	Blocks BlockSource
	// FromHeight is the first height delivered; 0 starts after the current
	// head. Resuming at a stored height may repeat events of that block.
	FromHeight int64
	// PollInterval paces the poll fallback (default 1s).
	PollInterval time.Duration
	// RetryInterval paces WebSocket reconnects while polling (default 5s).
	RetryInterval time.Duration
	// StallTimeout drops a WebSocket that delivers no block for this long
	// (default 30s).
	StallTimeout time.Duration
	Logger       *slog.Logger
}

// Feed opens event subscriptions.
type Feed struct{ cfg Config }

// New returns a Feed; cfg.Blocks is required.
func New(cfg Config) (*Feed, error) {
	if cfg.Blocks == nil {
		return nil, errors.New("events: Blocks is required")
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = time.Second
	}
	if cfg.RetryInterval <= 0 {
		cfg.RetryInterval = 5 * time.Second
	}
	if cfg.StallTimeout <= 0 {
		cfg.StallTimeout = 30 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &Feed{cfg: cfg}, nil
}

// Subscribe streams events emitted by pkgPath whose type is in types (all
// types when empty), each event once. The channel closes when ctx ends.
func (f *Feed) Subscribe(ctx context.Context, pkgPath string, types []string) (<-chan Event, error) {
	if pkgPath == "" {
		return nil, errors.New("events: empty pkgPath")
	}
	next := f.cfg.FromHeight
	if next <= 0 {
		head, err := f.cfg.Blocks.Head(ctx)
		if err != nil {
			return nil, fmt.Errorf("events: head: %w", err)
		}
		next = head + 1
	}
	s := &sub{
		cfg:   f.cfg,
		log:   f.cfg.Logger.With("pkg", pkgPath),
		match: newMatcher(pkgPath, types),
		out:   make(chan Event, 64),
		seen:  map[string]int64{},
		next:  next,
	}
	go s.run(ctx)
	return s.out, nil
}

type matcher struct {
	pkg   string
	types map[string]bool
}

func newMatcher(pkg string, types []string) matcher {
	m := matcher{pkg: pkg}
	if len(types) > 0 {
		m.types = map[string]bool{}
		for _, t := range types {
			m.types[t] = true
		}
	}
	return m
}

func (m matcher) ok(pkg, typ string) bool {
	return pkg == m.pkg && (m.types == nil || m.types[typ])
}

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
)

type sub struct {
	cfg   Config
	log   *slog.Logger
	match matcher
	out   chan Event

	// seen holds emitted keys at heights >= floor; sources re-scan at most
	// back to floor, so older keys cannot repeat.
	seen  map[string]int64
	floor int64
	// next is the first height not yet fully scanned by polling.
	next int64
}

func (s *sub) run(ctx context.Context) {
	defer close(s.out)
	for ctx.Err() == nil {
		if s.cfg.IndexerWS != "" {
			err := s.stream(ctx)
			if ctx.Err() != nil {
				return
			}
			s.log.Warn("indexer stream down, polling", "err", err, "from", s.next)
		}
		s.pollUntil(ctx, time.Now().Add(s.cfg.RetryInterval))
	}
}

// pollUntil scans blocks from s.next to the head until deadline (forever
// without an indexer).
func (s *sub) pollUntil(ctx context.Context, deadline time.Time) {
	for {
		if err := s.pollOnce(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("poll", "err", err, "at", s.next)
		}
		if s.cfg.IndexerWS != "" && !time.Now().Before(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.cfg.PollInterval):
		}
	}
}

// pollOnce scans s.next..head.
func (s *sub) pollOnce(ctx context.Context) error {
	head, err := s.cfg.Blocks.Head(ctx)
	if err != nil {
		return err
	}
	return s.scanTo(ctx, head)
}

func (s *sub) scanTo(ctx context.Context, head int64) error {
	for ; s.next <= head; s.next++ {
		evs, err := s.cfg.Blocks.Events(ctx, s.next)
		if err != nil {
			return fmt.Errorf("height %d: %w", s.next, err)
		}
		for _, e := range evs {
			if s.match.ok(e.PkgPath, e.Type) {
				if !s.emit(ctx, e) {
					return ctx.Err()
				}
			}
		}
	}
	s.prune(s.next - 1)
	return nil
}

// emit sends e unless already sent; false when ctx ended.
func (s *sub) emit(ctx context.Context, e Event) bool {
	if e.Height < s.floor {
		return true
	}
	k := e.Key()
	if _, dup := s.seen[k]; dup {
		return true
	}
	select {
	case s.out <- e:
		s.seen[k] = e.Height
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *sub) prune(floor int64) {
	if floor <= s.floor {
		return
	}
	s.floor = floor
	for k, h := range s.seen {
		if h < floor {
			delete(s.seen, k)
		}
	}
}
