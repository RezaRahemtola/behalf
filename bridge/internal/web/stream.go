package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"behalf/bridge/internal/events"
)

// The activity feed: one shared follower of the escrow's events (the hub)
// keeps an ordered in-memory log over the app lookback, and each
// /api/events stream reads that log after its cursor, keeping only the
// events of its address. Every event id is its chain position
// "<height>:<txIndex>:<index>", so a stream resumed with Last-Event-ID
// repeats and skips nothing the log still holds.

// StreamTypes are the escrow events the activity feed carries.
var StreamTypes = []string{
	"GrantOpened", "GrantDelegated", "Revoked", "Withdrawn", "AP2Bound",
	"HoldAuthorized", "HoldCaptured", "HoldVoided", "HoldReclaimed", "Denied",
	"ApprovalRequested", "ApprovalGranted", "ApprovalRejected", "ApprovalExpired", "ApprovalCancelled",
}

const (
	// maxLogEvents bounds the hub's log; a cursor older than the log's
	// first event gets a reset.
	maxLogEvents = 20000
	// maxGrantParties bounds the grant owner cache; it is cleared when full.
	maxGrantParties = 50000
	// initialEvents is how many past events a stream without a cursor
	// starts with.
	initialEvents = 100
	streamWrite   = 10 * time.Second
	// maxTimedBlocks bounds the block time lookups of one refresh.
	maxTimedBlocks = 256
	// streamChunk is how many events one write (and its deadline) carries.
	streamChunk = 50
)

// pos is an event's chain position, the order of the log.
type pos struct {
	h      int64
	tx, ix int
}

func (p pos) less(q pos) bool {
	if p.h != q.h {
		return p.h < q.h
	}
	if p.tx != q.tx {
		return p.tx < q.tx
	}
	return p.ix < q.ix
}

func (p pos) String() string {
	return strconv.FormatInt(p.h, 10) + ":" + strconv.Itoa(p.tx) + ":" + strconv.Itoa(p.ix)
}

// parsePos reads an event id; ok is false for anything not canonical.
func parsePos(s string) (pos, bool) {
	parts := strings.Split(s, ":")
	if len(parts) != 3 || len(s) > 64 {
		return pos{}, false
	}
	h, err1 := strconv.ParseInt(parts[0], 10, 64)
	tx, err2 := strconv.Atoi(parts[1])
	ix, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || h < 1 || tx < 0 || ix < 0 {
		return pos{}, false
	}
	p := pos{h, tx, ix}
	return p, p.String() == s
}

type logEntry struct {
	pos     pos
	parties [2]string // owner, approver; "" when none
	data    []byte    // the SSE data line's JSON
}

func (e *logEntry) concerns(addr string) bool { return e.parties[0] == addr || e.parties[1] == addr }

// streamEvent is the JSON each SSE message carries.
type streamEvent struct {
	ID     string            `json:"id"`
	Type   string            `json:"type"`
	Height int64             `json:"height"`
	Tx     string            `json:"tx"`
	Attrs  map[string]string `json:"attrs"`
	// Time is the event's block time (unix seconds), else when the bridge
	// first saw it; unset when neither is known.
	Time int64 `json:"time,omitempty"`
}

type grantParties struct{ owner, approver string }

type hub struct {
	s *Server
	// tick paces log refreshes; an event from the live subscription
	// triggers one at once.
	tick      time.Duration
	heartbeat time.Duration
	maxLog    int
	// timesBudget bounds one refresh's block time lookups.
	timesBudget time.Duration

	mu      sync.Mutex
	log     []logEntry
	floor   pos   // every event after floor is in the log, up to scanned
	scanned int64 // last height scanned in full
	started bool  // the first scan is done
	changed chan struct{}
	ready   chan struct{} // closed after the first scan
	done    chan struct{} // closed when the hub stops
	streams int
	perIP   map[string]int
	grants  map[string]grantParties
}

func newHub(s *Server) *hub {
	return &hub{
		s: s, tick: time.Second, heartbeat: 15 * time.Second, maxLog: maxLogEvents, timesBudget: 10 * time.Second,
		changed: make(chan struct{}), ready: make(chan struct{}), done: make(chan struct{}),
		perIP: map[string]int{}, grants: map[string]grantParties{},
	}
}

// run follows the escrow until ctx ends, then ends every stream.
func (h *hub) run(ctx context.Context) {
	defer close(h.done)
	wake := make(chan struct{}, 1)
	go h.subscribe(ctx, wake)
	delay := h.tick
	for {
		if err := h.refresh(ctx); err != nil && ctx.Err() == nil {
			delay = min(max(2*delay, h.tick), maxRefreshBackoff)
			delay += rand.N(delay/5 + 1)
			h.s.cfg.Logger.Warn("activity feed refresh", "err", err, "retry_in", delay.Round(time.Millisecond))
		} else {
			delay = h.tick
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-wake:
			t.Stop()
		}
	}
}

const maxRefreshBackoff = time.Minute

// subscribe turns live escrow events into refresh wake-ups; the log itself
// is only ever filled from History, in chain order.
func (h *hub) subscribe(ctx context.Context, wake chan<- struct{}) {
	for ctx.Err() == nil {
		ch, err := h.s.feed.Subscribe(ctx, h.s.cfg.Escrow, StreamTypes)
		if err == nil {
			for range ch {
				select {
				case wake <- struct{}{}:
				default:
				}
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

// refresh appends the events of the blocks indexed since the last scan.
// Nothing advances on an error, so the next refresh retries the same range.
func (h *hub) refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	s := h.s
	head, err := s.chain.Height(ctx)
	if err != nil {
		return err
	}
	indexed, err := s.feed.IndexedHeight(ctx)
	if err != nil {
		return err
	}
	to := min(head, indexed)
	h.mu.Lock()
	from, first := h.scanned+1, !h.started
	h.mu.Unlock()
	if first {
		from = max(1, head-s.cfg.App.Lookback+1)
	}
	floor := pos{from - 1, math.MaxInt, math.MaxInt}
	if from > to {
		if first {
			h.commit(nil, from-1, &floor)
		}
		return nil
	}
	evs, err := s.feed.History(ctx, s.cfg.Escrow, StreamTypes, from, to)
	if err != nil {
		return err
	}
	entries := make([]logEntry, 0, len(evs))
	var seen int64
	if !first {
		seen = s.cfg.Now().Unix()
	}
	times := h.blockTimes(ctx, evs)
	for _, e := range evs {
		p, err := h.parties(ctx, e)
		if err != nil {
			return err
		}
		ps := pos{e.Height, e.TxIndex, e.Index}
		t := seen
		if bt, ok := times[e.Height]; ok {
			t = bt
		}
		data, _ := json.Marshal(streamEvent{ID: ps.String(), Type: e.Type, Height: e.Height, Tx: e.TxHash, Attrs: e.Attrs, Time: t})
		entries = append(entries, logEntry{pos: ps, parties: p, data: data})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].pos.less(entries[j].pos) })
	if !first {
		h.commit(entries, to, nil)
	} else {
		h.commit(entries, to, &floor)
	}
	return nil
}

// blockTimer reads a block's time; a chain without it leaves scanned events
// untimed and live ones at the time the bridge saw them.
type blockTimer interface {
	BlockTimeAt(ctx context.Context, height int64) (time.Time, error)
}

// blockTimes looks up the times of the newest maxTimedBlocks distinct
// heights of evs; a failed lookup leaves that height out.
func (h *hub) blockTimes(ctx context.Context, evs []events.Event) map[int64]int64 {
	bt, ok := h.s.chain.(blockTimer)
	if !ok || len(evs) == 0 {
		return nil
	}
	var heights []int64
	seen := map[int64]bool{}
	for _, e := range evs {
		if !seen[e.Height] {
			seen[e.Height] = true
			heights = append(heights, e.Height)
		}
	}
	sort.Slice(heights, func(i, j int) bool { return heights[i] > heights[j] })
	heights = heights[:min(len(heights), maxTimedBlocks)]
	out := make(map[int64]int64, len(heights))
	// One budget for the whole batch: a slow node leaves the rest untimed
	// rather than holding up the feed.
	h.mu.Lock()
	budget := h.timesBudget
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, hh := range heights {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			if ctx.Err() != nil {
				return
			}
			if t, err := bt.BlockTimeAt(ctx, hh); err == nil && !t.IsZero() {
				mu.Lock()
				out[hh] = t.Unix()
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

// commit appends entries (all after the log's last), marks to as scanned
// and wakes the streams; floor is set on the first commit only.
func (h *hub) commit(entries []logEntry, to int64, floor *pos) {
	h.mu.Lock()
	defer h.mu.Unlock()
	first := floor != nil
	if first {
		h.floor, h.started = *floor, true
	}
	for _, e := range entries {
		if n := len(h.log); n > 0 && !h.log[n-1].pos.less(e.pos) {
			continue
		}
		h.log = append(h.log, e)
	}
	if over := len(h.log) - h.maxLog; over > 0 {
		h.floor = h.log[over-1].pos
		h.log = append([]logEntry(nil), h.log[over:]...)
	}
	h.scanned = to
	if first {
		close(h.ready)
	}
	if len(entries) > 0 || first {
		close(h.changed)
		h.changed = make(chan struct{})
	}
}

// parties are the owner and approver an event concerns: its own owner and
// approver attributes, else those of its grant.
func (h *hub) parties(ctx context.Context, e events.Event) ([2]string, error) {
	p := [2]string{e.Attrs["owner"], e.Attrs["approver"]}
	approval := strings.HasPrefix(e.Type, "Approval")
	if p[0] != "" && (p[1] != "" || !approval) {
		return p, nil
	}
	id := e.Attrs["grant"]
	if id == "" {
		id = e.Attrs["id"]
	}
	if !validGrant(id) {
		return p, nil
	}
	g, err := h.grant(ctx, id)
	if err != nil {
		return p, err
	}
	if p[0] == "" {
		p[0] = g.owner
	}
	if p[1] == "" && approval {
		p[1] = g.approver
	}
	return p, nil
}

// grant resolves a grant's owner and its root's approver, both immutable;
// unknown grants resolve to none.
func (h *hub) grant(ctx context.Context, id string) (grantParties, error) {
	h.mu.Lock()
	g, ok := h.grants[id]
	h.mu.Unlock()
	if ok {
		return g, nil
	}
	raw, head, err := h.s.getGrant(ctx, id)
	if err != nil {
		return g, err
	}
	if head == nil {
		return g, nil
	}
	g.owner = head.Owner
	if root := strconv.FormatUint(head.Root, 10); head.Parent != 0 && root != id {
		r, err := h.grant(ctx, root)
		if err != nil {
			return g, err
		}
		g.approver = r.approver
	} else {
		var gi grantInfo
		json.Unmarshal([]byte(raw), &gi)
		g.approver = gi.Approver
	}
	h.mu.Lock()
	if len(h.grants) >= maxGrantParties {
		clear(h.grants)
	}
	h.grants[id] = g
	h.mu.Unlock()
	return g, nil
}

var errStreamCap = errors.New("too many event streams")

func (h *hub) acquire(ip string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	app := h.s.cfg.App
	if h.streams >= app.MaxStreams || h.perIP[ip] >= app.MaxStreamsPerIP {
		return errStreamCap
	}
	h.streams++
	h.perIP[ip]++
	return nil
}

func (h *hub) release(ip string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.streams--
	if h.perIP[ip]--; h.perIP[ip] <= 0 {
		delete(h.perIP, ip)
	}
}

// after returns addr's log entries after cursor, the position read up to
// (the log's last), whether cursor is older than the log's floor, and the
// channel the next change closes.
func (h *hub) after(addr string, cursor pos, limit int) (out []logEntry, last pos, reset bool, changed <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	changed = h.changed
	if cursor.less(h.floor) {
		reset, cursor = true, h.floor
	}
	last = cursor
	i := sort.Search(len(h.log), func(i int) bool { return cursor.less(h.log[i].pos) })
	for _, e := range h.log[i:] {
		if e.concerns(addr) {
			out = append(out, e)
		}
	}
	if n := len(h.log); n > 0 && last.less(h.log[n-1].pos) {
		last = h.log[n-1].pos
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, last, reset, changed
}

func (s *Server) apiEvents(w http.ResponseWriter, r *http.Request) {
	h := s.hub
	addr := r.URL.Query().Get("address")
	if !validAddress(addr) {
		badRequest(w, "address must be a g1 address")
		return
	}
	var cursor *pos
	id := r.Header.Get("Last-Event-ID")
	if id == "" {
		id = r.URL.Query().Get("after")
	}
	if id != "" {
		p, ok := parsePos(id)
		if !ok {
			badRequest(w, "Last-Event-ID must be <height>:<txIndex>:<index>")
			return
		}
		cursor = &p
	}
	ip := s.clientIP(r)
	if err := h.acquire(ip); err != nil {
		w.Header().Set("Retry-After", "30")
		writeValue(w, http.StatusTooManyRequests, map[string]string{"error": err.Error()})
		return
	}
	defer h.release(ip)

	rc := http.NewResponseController(w)
	hdr := w.Header()
	hdr.Set("Content-Type", "text/event-stream")
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	send := func(chunk string) bool {
		rc.SetWriteDeadline(time.Now().Add(streamWrite))
		if _, err := w.Write([]byte(chunk)); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !send("retry: 3000\n\n") {
		return
	}
	beat := time.NewTicker(h.heartbeat)
	defer beat.Stop()
	wait := func(ch <-chan struct{}) bool {
		for {
			select {
			case <-ch:
				return true
			case <-r.Context().Done():
				return false
			case <-h.done:
				return false
			case <-beat.C:
				if !send(": ping\n\n") {
					return false
				}
			}
		}
	}
	if !wait(h.ready) {
		return
	}

	var at pos
	limit := 0
	if cursor != nil {
		at = *cursor
	} else {
		limit = initialEvents
	}
	first := true
	for {
		entries, last, reset, changed := h.after(addr, at, limit)
		var b strings.Builder
		// A stream without a cursor starts from the zero position, which is
		// always before the floor; any later fall-off is a real gap.
		if reset && (cursor != nil || !first) {
			b.WriteString("event: reset\ndata: {}\n\n")
		}
		for i, e := range entries {
			fmt.Fprintf(&b, "id: %s\ndata: %s\n\n", e.pos, e.data)
			// Each chunk gets its own write deadline, so a large backlog to a
			// slow reader is not cut off by one deadline.
			if (i+1)%streamChunk == 0 {
				if !send(b.String()) {
					return
				}
				b.Reset()
			}
		}
		if first {
			b.WriteString("event: ready\ndata: {}\n\n")
		}
		if b.Len() > 0 && !send(b.String()) {
			return
		}
		at, limit, first = last, 0, false
		if !wait(changed) {
			return
		}
	}
}
