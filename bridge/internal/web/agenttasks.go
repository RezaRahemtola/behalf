package web

import (
	"context"
	"sync"
	"time"

	"behalf/bridge/internal/a2a"
	"behalf/bridge/internal/events"
)

// taskCounts is a realm agent's A2A tasks by their latest TaskUpdated state.
type taskCounts struct {
	Total     int `json:"total"`
	Completed int `json:"completed"`
	Failed    int `json:"failed"`
	Canceled  int `json:"canceled"`
	Rejected  int `json:"rejected"`
	Open      int `json:"open"` // not in a terminal state
}

// maxTasksPerRealm caps the tasks remembered per realm; past it new task
// ids are not counted.
const maxTasksPerRealm = 100000

// taskIndex follows the TaskUpdated events of the realm agents over the app
// lookback, then incrementally: every refresh scans only blocks after the
// last one scanned.
type taskIndex struct {
	mu      sync.Mutex
	scanned int64
	at      time.Time
	ok      bool                         // a scan completed
	state   map[string]map[string]string // realm -> task -> latest state
}

func newTaskIndex() *taskIndex { return &taskIndex{state: map[string]map[string]string{}} }

// apply records e; events must come oldest first.
func (ix *taskIndex) apply(e events.Event) {
	task, st := e.Attrs["task"], e.Attrs["state"]
	if task == "" || st == "" {
		return
	}
	m := ix.state[e.PkgPath]
	if m == nil {
		m = map[string]string{}
		ix.state[e.PkgPath] = m
	}
	if _, seen := m[task]; !seen && len(m) >= maxTasksPerRealm {
		return
	}
	m[task] = st
}

func (ix *taskIndex) counts(realm string) taskCounts {
	var c taskCounts
	for _, st := range ix.state[realm] {
		c.Total++
		switch st {
		case "TASK_STATE_COMPLETED":
			c.Completed++
		case "TASK_STATE_FAILED":
			c.Failed++
		case "TASK_STATE_CANCELED":
			c.Canceled++
		case "TASK_STATE_REJECTED":
			c.Rejected++
		default:
			c.Open++
		}
	}
	return c
}

// taskCounts returns each realm's counts, refreshed at most every listTTL;
// nil when no scan has completed. A failed refresh is logged and serves the
// last counts. Rescanning a range is harmless: each task keeps its latest
// state.
func (s *Server) taskCounts(ctx context.Context, realms []string) map[string]taskCounts {
	if s.feed == nil || s.cfg.App == nil || len(realms) == 0 {
		return nil
	}
	ix := s.tasks
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if err := ix.refresh(ctx, s, realms); err != nil {
		s.cfg.Logger.Warn("agents directory: task events", "err", err)
	}
	if !ix.ok {
		return nil
	}
	out := make(map[string]taskCounts, len(realms))
	for _, r := range realms {
		out[r] = ix.counts(r)
	}
	return out
}

func (ix *taskIndex) refresh(ctx context.Context, s *Server, realms []string) error {
	now := s.cfg.Now()
	if !ix.at.IsZero() && now.Sub(ix.at) < listTTL {
		return nil
	}
	head, err := s.chain.Height(ctx)
	if err != nil {
		return err
	}
	indexed, err := s.feed.IndexedHeight(ctx)
	if err != nil {
		return err
	}
	from := max(1, head-s.cfg.App.Lookback+1, ix.scanned+1)
	to := min(head, indexed)
	if from <= to {
		for _, r := range realms {
			evs, err := s.feed.History(ctx, r, a2a.TaskEvents, from, to)
			if err != nil {
				return err
			}
			for _, e := range evs {
				ix.apply(e)
			}
		}
		ix.scanned = to
	}
	ix.ok, ix.at = true, now
	return nil
}
