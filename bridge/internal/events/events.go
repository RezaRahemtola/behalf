// Package events streams gno events from the tx-indexer's getTransactions
// subscription, falling back to polling (the indexer's GraphQL, else node
// blocks over RPC) while the indexer WebSocket is down. A Feed runs one
// upstream for all its subscriptions, whatever their realm.
package events

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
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
	// "ws://127.0.0.1:8546/graphql/query"; its http(s) form serves queries.
	// Empty means poll node blocks only.
	IndexerWS string
	// Blocks reads node blocks: the poll fallback while the indexer is
	// unreachable, and History without an indexer.
	Blocks BlockSource
	// FromHeight is the first height delivered; 0 starts after the current
	// head. Resuming at a stored height may repeat events of that block.
	FromHeight int64
	// PollInterval paces the poll fallback (default 5s).
	PollInterval time.Duration
	// MaxBackoff caps the delay after failed polls and reconnects (default
	// 60s).
	MaxBackoff time.Duration
	// RetryInterval is the first WebSocket reconnect delay while polling
	// (default 5s); it doubles up to MaxBackoff while reconnects keep failing.
	RetryInterval time.Duration
	// StallTimeout drops a WebSocket that delivers no block for this long
	// (default 30s).
	StallTimeout time.Duration
	Logger       *slog.Logger
}

// Feed opens event subscriptions, all served by one upstream that runs while
// any subscription is open.
type Feed struct {
	cfg Config
	hc  *http.Client // indexer queries

	mu  sync.Mutex
	hub *hub

	head, indexed cached
}

// New returns a Feed; cfg.Blocks is required.
func New(cfg Config) (*Feed, error) {
	if cfg.Blocks == nil {
		return nil, errors.New("events: Blocks is required")
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 5 * time.Second
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = time.Minute
	}
	cfg.MaxBackoff = max(cfg.MaxBackoff, cfg.PollInterval)
	if cfg.RetryInterval <= 0 {
		cfg.RetryInterval = 5 * time.Second
	}
	if cfg.StallTimeout <= 0 {
		cfg.StallTimeout = 30 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &Feed{cfg: cfg, hc: &http.Client{Timeout: time.Minute}}, nil
}

// Subscribe streams events emitted by pkgPath whose type is in types (all
// types when empty), each event once. The channel closes when ctx ends.
func (f *Feed) Subscribe(ctx context.Context, pkgPath string, types []string) (<-chan Event, error) {
	if pkgPath == "" {
		return nil, errors.New("events: empty pkgPath")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hub == nil {
		start := f.cfg.FromHeight
		if start <= 0 {
			head, err := f.startHead(ctx)
			if err != nil {
				return nil, err
			}
			start = head + 1
		}
		hctx, cancel := context.WithCancel(context.Background())
		f.hub = newHub(f, start, cancel)
		go f.hub.run(hctx)
	}
	s := f.hub.add(newMatcher(pkgPath, types))
	go f.pump(ctx, f.hub, s)
	return s.out, nil
}

// pump hands s's queue to its channel until ctx ends, then drops s, stopping
// the hub with its last subscription.
func (f *Feed) pump(ctx context.Context, h *hub, s *sub) {
	defer func() {
		f.mu.Lock()
		if h.remove(s) == 0 && f.hub == h {
			f.hub = nil
			h.cancel()
		}
		f.mu.Unlock()
		close(s.out)
	}()
	for {
		s.mu.Lock()
		q := s.q
		s.q = nil
		s.mu.Unlock()
		for _, e := range q {
			select {
			case s.out <- e:
			case <-ctx.Done():
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
	}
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

// ok reports whether an event matches; the zero matcher matches all.
func (m matcher) ok(pkg, typ string) bool {
	return (m.pkg == "" || pkg == m.pkg) && (m.types == nil || m.types[typ])
}

// sub is one subscription: events from height from on that match.
type sub struct {
	match matcher
	from  int64
	out   chan Event

	mu   sync.Mutex
	q    []Event
	wake chan struct{}
}

// push queues e without blocking the hub.
func (s *sub) push(e Event) {
	s.mu.Lock()
	s.q = append(s.q, e)
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
