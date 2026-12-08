package web

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"behalf/bridge/internal/events"
)

type sseMsg struct {
	id, event string
	data      streamEvent
}

type sseConn struct {
	resp *http.Response
	msgs chan sseMsg
	ping chan struct{}
}

type streamFixture struct {
	c    *fakeChain
	feed *fakeFeed
	srv  *httptest.Server
	s    *Server
	stop context.CancelFunc
	done chan struct{}
}

func newStreams(t *testing.T, app App, hist ...events.Event) *streamFixture {
	t.Helper()
	return newStreamsAt(t, app, 100, hist...)
}

// newStreamsAt starts the hub with the chain and indexer at height.
func newStreamsAt(t *testing.T, app App, height int64, hist ...events.Event) *streamFixture {
	t.Helper()
	return newStreamsWith(t, app, height, nil, hist...)
}

func newStreamsAtTimes(t *testing.T, times map[int64]time.Time, hist ...events.Event) *streamFixture {
	t.Helper()
	return newStreamsWith(t, App{}, 100, times, hist...)
}

// Block time lookups that outlast their budget leave events untimed and
// the feed flowing.
func TestEventsBlockTimesBudget(t *testing.T) {
	f := newStreamsWith(t, App{}, 100, map[int64]time.Time{10: {}, 12: time.Unix(1_700_000_012, 0)}, twoOwners...)
	f.s.hub.mu.Lock()
	f.s.hub.timesBudget = 50 * time.Millisecond
	f.s.hub.mu.Unlock()
	c, _ := f.open(t, owner, "", "")
	b := c.backlog(t)
	if b[0].data.Height != 10 || b[0].data.Time != 0 {
		t.Fatalf("stalled block timed: %+v", b[0].data)
	}
}

func newStreamsWith(t *testing.T, app App, height int64, times map[int64]time.Time, hist ...events.Event) *streamFixture {
	t.Helper()
	c := &fakeChain{height: height, times: times, grants: map[string]string{
		"3": grantJSON(3, 0, 3, owner, "5", 10, 0, 0),
		"5": grantJSON(5, 3, 3, owner, "", 0, 0, 0),
		"9": grantJSON(9, 0, 9, other, "", 1, 0, 0),
	}}
	feed := &fakeFeed{indexed: height, history: hist}
	if app.RPCPublic == "" {
		app.RPCPublic = "http://127.0.0.1:26657"
	}
	s, err := New(c, feed, Config{
		BaseURL: "https://bridge.example", Escrow: escrow, Gnoweb: "https://gnoweb.example",
		App: &app, RateLimit: RateLimit{PerSecond: 1000, Burst: 1000}, TrustForwardedFor: true,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.hub.tick = 20 * time.Millisecond
	f := &streamFixture{c: c, feed: feed, srv: httptest.NewServer(s.Handler()), s: s, done: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	f.stop = cancel
	go func() { s.Run(ctx); close(f.done) }()
	t.Cleanup(func() { cancel(); <-f.done; f.srv.Close() })
	return f
}

// add appends events to the chain at height h and lets the indexer reach it.
func (f *streamFixture) add(h int64, evs ...events.Event) {
	f.feed.mu.Lock()
	f.feed.history = append(f.feed.history, evs...)
	f.feed.indexed = h
	f.feed.mu.Unlock()
	f.c.mu.Lock()
	f.c.height = h
	f.c.mu.Unlock()
}

func (f *streamFixture) open(t *testing.T, addr, lastID, ip string) (*sseConn, int) {
	t.Helper()
	req, _ := http.NewRequest("GET", f.srv.URL+"/api/events?address="+addr, nil)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	if ip != "" {
		req.Header.Set("X-Forwarded-For", ip)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, resp.StatusCode
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	c := &sseConn{resp: resp, msgs: make(chan sseMsg, 100), ping: make(chan struct{}, 100)}
	go func() {
		defer close(c.msgs)
		sc := bufio.NewScanner(resp.Body)
		var m sseMsg
		var data string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if data != "" {
					json.Unmarshal([]byte(data), &m.data)
					c.msgs <- m
				}
				m, data = sseMsg{}, ""
			case strings.HasPrefix(line, ": ping"):
				c.ping <- struct{}{}
			case strings.HasPrefix(line, "id: "):
				m.id = line[4:]
			case strings.HasPrefix(line, "event: "):
				m.event = line[7:]
			case strings.HasPrefix(line, "data: "):
				data = line[6:]
			}
		}
	}()
	t.Cleanup(func() { resp.Body.Close() })
	return c, 200
}

// until reads messages up to and including the ready event (or n data
// events when ready was already seen).
func (c *sseConn) next(t *testing.T) sseMsg {
	t.Helper()
	select {
	case m, ok := <-c.msgs:
		if !ok {
			t.Fatal("stream closed")
		}
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return sseMsg{}
}

func (c *sseConn) backlog(t *testing.T) []sseMsg {
	t.Helper()
	var out []sseMsg
	for {
		m := c.next(t)
		if m.event == "ready" {
			return out
		}
		out = append(out, m)
	}
}

// take reads n data events, whether backlog or live, then checks nothing
// else follows.
func (c *sseConn) take(t *testing.T, n int) []sseMsg {
	t.Helper()
	var out []sseMsg
	for len(out) < n {
		if m := c.next(t); m.event == "" {
			out = append(out, m)
		}
	}
	select {
	case m := <-c.msgs:
		if m.event == "" {
			t.Fatalf("extra event %+v after %s", m, ids(out))
		}
	case <-time.After(100 * time.Millisecond):
	}
	return out
}

func ids(ms []sseMsg) string {
	var s []string
	for _, m := range ms {
		s = append(s, m.id+"/"+m.data.Type)
	}
	return strings.Join(s, " ")
}

func at(typ string, h int64, tx, ix int, attrs ...string) events.Event {
	e := ev(typ, h, attrs...)
	e.TxIndex, e.Index = tx, ix
	return e
}

var twoOwners = []events.Event{
	at("GrantOpened", 10, 0, 0, "id", "3", "owner", owner, "agent", agentKey),
	at("GrantOpened", 10, 1, 0, "id", "9", "owner", other, "agent", agentKey),
	at("GrantDelegated", 11, 0, 2, "id", "5", "parent", "3"),
	at("HoldAuthorized", 12, 0, 0, "hold", "3/a", "grant", "5", "owner", owner, "agent", agentKey, "payee", other, "amount", "5", "paymentId", "a"),
	at("Denied", 12, 0, 1, "grant", "9", "owner", other, "reason", "payee_not_allowed"),
	at("Revoked", 13, 0, 0, "id", "9"),
	at("Withdrawn", 13, 1, 0, "id", "3", "amount", "1"),
	at("ApprovalRequested", 14, 0, 0, "task", "3.big.1", "grant", "5", "owner", owner, "approver", approver),
	at("ApprovalGranted", 15, 0, 0, "task", "3.big.1", "grant", "5", "paymentId", "big"),
	at("AP2Bound", 16, 0, 0, "grant", "77"),
}

// Each address gets only its own events: by attribute, else by its
// grant's owner (or the root's approver for approval events).
func TestEventsFilter(t *testing.T) {
	f := newStreams(t, App{}, twoOwners...)
	n := 0
	for addr, want := range map[string]string{
		owner:    "10:0:0/GrantOpened 11:0:2/GrantDelegated 12:0:0/HoldAuthorized 13:1:0/Withdrawn 14:0:0/ApprovalRequested 15:0:0/ApprovalGranted",
		other:    "10:1:0/GrantOpened 12:0:1/Denied 13:0:0/Revoked",
		approver: "14:0:0/ApprovalRequested 15:0:0/ApprovalGranted",
		agentKey: "",
	} {
		n++
		c, _ := f.open(t, addr, "", "10.0.1."+itoa(n))
		if got := ids(c.backlog(t)); got != want {
			t.Errorf("%s:\n got  %s\n want %s", addr, got, want)
		}
	}
	c, _ := f.open(t, owner, "", "")
	if b := c.backlog(t); b[0].data.Attrs["agent"] != agentKey || b[0].data.Height != 10 || b[0].data.ID != b[0].id {
		t.Fatalf("payload %+v", b[0])
	}
	for _, path := range []string{"/api/events", "/api/events?address=G1X", "/api/events?address=" + owner + "&after=1:2"} {
		resp, err := http.Get(f.srv.URL + path)
		if err != nil || resp.StatusCode != 400 {
			t.Fatalf("%s: %v %v", path, resp.StatusCode, err)
		}
		resp.Body.Close()
	}
}

// A stream resumed with Last-Event-ID repeats nothing and misses nothing,
// including events that landed while it was down.
func TestEventsResume(t *testing.T) {
	f := newStreams(t, App{Lookback: 95}, twoOwners...)
	c, _ := f.open(t, owner, "", "")
	first := c.backlog(t)
	live := at("HoldCaptured", 120, 0, 0, "hold", "3/a", "grant", "5", "owner", owner)
	f.add(120, live, at("HoldAuthorized", 120, 0, 1, "hold", "9/z", "grant", "9", "owner", other))
	if m := c.next(t); m.id != "120:0:0" || m.data.Type != "HoldCaptured" || m.data.Time == 0 || first[0].data.Time != 0 {
		t.Fatalf("live %+v", m)
	}
	c.resp.Body.Close()

	// Down after the third event; three more land meanwhile, one of them
	// in the same block as the last one seen.
	f.add(122,
		at("HoldVoided", 121, 0, 0, "hold", "3/b", "grant", "3", "owner", owner),
		at("ApprovalCancelled", 122, 3, 1, "task", "3.x.2", "grant", "3"),
		at("ApprovalExpired", 122, 3, 4, "task", "3.y.3", "grant", "5"),
	)
	r, _ := f.open(t, owner, first[2].id, "10.0.0.2")
	got := ids(r.take(t, 7))
	want := "13:1:0/Withdrawn 14:0:0/ApprovalRequested 15:0:0/ApprovalGranted 120:0:0/HoldCaptured 121:0:0/HoldVoided 122:3:1/ApprovalCancelled 122:3:4/ApprovalExpired"
	if got != want {
		t.Fatalf("resumed:\n got  %s\n want %s", got, want)
	}
	r2, _ := f.open(t, owner, "122:3:1", "10.0.0.3")
	if got := ids(r2.take(t, 1)); got != "122:3:4/ApprovalExpired" {
		t.Fatalf("same-block resume: %s", got)
	}
	// A cursor older than the log (from height 6) gets a reset first.
	r3, _ := f.open(t, owner, "1:0:0", "10.0.0.4")
	if m := r3.next(t); m.event != "reset" {
		t.Fatalf("no reset: %+v", m)
	}
}

// Streams are capped per IP and in total; heartbeats keep idle streams
// open, and stopping the server ends them.
func TestEventsCapsHeartbeatShutdown(t *testing.T) {
	f := newStreams(t, App{MaxStreams: 6}, twoOwners...)
	f.s.hub.heartbeat = 30 * time.Millisecond
	var conns []*sseConn
	for i := 0; i < 4; i++ {
		c, code := f.open(t, owner, "", "198.51.100.1")
		if code != 200 {
			t.Fatalf("stream %d: %d", i, code)
		}
		conns = append(conns, c)
	}
	if _, code := f.open(t, owner, "", "198.51.100.1"); code != 429 {
		t.Fatalf("fifth stream from one IP: %d", code)
	}
	for i := 0; i < 2; i++ {
		if _, code := f.open(t, other, "", "198.51.100.2"); code != 200 {
			t.Fatalf("other IP %d: %d", i, code)
		}
	}
	if _, code := f.open(t, other, "", "198.51.100.3"); code != 429 {
		t.Fatalf("over the global cap: %d", code)
	}
	conns[0].resp.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, code := f.open(t, owner, "", "198.51.100.1")
		if code == 200 {
			conns[0] = c
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a closed stream's slot was not freed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case <-conns[1].ping:
	case <-time.After(5 * time.Second):
		t.Fatal("no heartbeat")
	}
	f.stop()
	for _, c := range conns {
		deadline := time.After(5 * time.Second)
		for open := true; open; {
			select {
			case _, open = <-c.msgs:
			case <-deadline:
				t.Fatal("stream not ended on shutdown")
			}
		}
	}
}

// The inbox lists only tasks a fresh read shows pending before their
// deadline; decided, expired and gone tasks drop out for good.
func TestApprovalsInbox(t *testing.T) {
	f := newAPI(t, RateLimit{})
	dl := now.Add(time.Hour).Unix()
	req := func(h int64, task, appr string) events.Event {
		return ev("ApprovalRequested", h, "task", task, "grant", "5", "owner", owner, "approver", appr, "payee", other, "amount", "7", "paymentId", "p")
	}
	f.c.tasks = map[string]string{
		"3.pending.1": task("3.pending.1", "5", "TASK_STATE_INPUT_REQUIRED", "", other, 7, dl),
		"3.newer.9":   task("3.newer.9", "5", "TASK_STATE_INPUT_REQUIRED", "", other, 8, dl),
		"3.late.2":    task("3.late.2", "5", "TASK_STATE_INPUT_REQUIRED", "", other, 7, now.Add(2*time.Second).Unix()),
		"3.done.3":    task("3.done.3", "5", "TASK_STATE_COMPLETED", "", other, 7, dl),
		"3.evt.4":     task("3.evt.4", "5", "TASK_STATE_INPUT_REQUIRED", "", other, 7, dl),
		"3.exp.5":     task("3.exp.5", "5", "TASK_STATE_CANCELED", "expired", other, 7, dl),
		"3.mine.7":    task("3.mine.7", "5", "TASK_STATE_INPUT_REQUIRED", "", other, 7, dl),
	}
	f.feed.history = append(f.feed.history,
		req(30, "3.pending.1", approver), req(31, "3.late.2", approver), req(32, "3.done.3", approver),
		req(33, "3.evt.4", approver), ev("ApprovalGranted", 34, "task", "3.evt.4", "grant", "5"),
		req(35, "3.exp.5", approver), req(36, "3.gone.6", approver), req(37, "3.mine.7", owner),
		req(38, "3.newer.9", approver),
	)
	code, body, _ := get(t, f.h, "/api/approvals?approver="+approver)
	got := decode[struct {
		Approver  string
		Approvals []approvalOut
	}](t, body)
	if code != 200 || got.Approver != approver || len(got.Approvals) != 2 {
		t.Fatalf("%d %s", code, body)
	}
	a := got.Approvals[0]
	if a.Task != "3.newer.9" || got.Approvals[1].Task != "3.pending.1" || a.Grant != "5" || a.Owner != owner || a.Agent != agentKey ||
		a.Payee != other || a.Amount != 8 || a.Deadline != dl || a.Height != 38 {
		t.Fatalf("%+v", got.Approvals)
	}
	if code, body, _ := get(t, f.h, "/api/approvals?approver="+owner); code != 200 || !strings.Contains(body, "3.mine.7") || strings.Contains(body, "pending") {
		t.Fatalf("owner inbox: %d %s", code, body)
	}
	// Settled tasks are never read again.
	*f.now = f.now.Add(listTTL)
	f.c.calls = 0
	get(t, f.h, "/api/approvals?approver="+approver)
	if f.c.calls != 2 {
		t.Fatalf("%d task reads, want 2", f.c.calls)
	}
	if code, _, _ := get(t, f.h, "/api/approvals?approver=nope"); code != 400 {
		t.Fatalf("bad approver: %d", code)
	}
}

// A chain younger than the indexer's first block starts the feed empty and
// fills it once blocks are indexed.
func TestEventsEmptyStart(t *testing.T) {
	f := newStreamsAt(t, App{}, 0)
	c, _ := f.open(t, owner, "", "")
	if b := c.backlog(t); len(b) != 0 {
		t.Fatalf("backlog %v", ids(b))
	}
	f.add(3, at("GrantOpened", 2, 0, 0, "id", "3", "owner", owner))
	if got := ids(c.take(t, 1)); got != "2:0:0/GrantOpened" {
		t.Fatalf("got %s", got)
	}
}

// A stream whose position falls off the log mid-stream gets a reset, then
// what the log still holds; a large backlog arrives whole across chunks.
func TestEventsResetMidStreamAndChunks(t *testing.T) {
	f := newStreams(t, App{Lookback: 95}, twoOwners...)
	c, _ := f.open(t, owner, "", "")
	c.backlog(t)
	f.s.hub.mu.Lock()
	f.s.hub.maxLog = 3
	f.s.hub.mu.Unlock()
	var burst []events.Event
	for i := 0; i < 5; i++ {
		burst = append(burst, at("HoldVoided", 120, 0, i, "hold", "3/b", "grant", "3", "owner", owner))
	}
	f.add(120, burst...)
	if m := c.next(t); m.event != "reset" {
		t.Fatalf("no reset: %+v", m)
	}
	if got := ids(c.take(t, 3)); got != "120:0:2/HoldVoided 120:0:3/HoldVoided 120:0:4/HoldVoided" {
		t.Fatalf("after reset: %s", got)
	}

	var many []events.Event
	for i := 0; i < 3*streamChunk+7; i++ {
		many = append(many, at("HoldVoided", 90, 0, i, "hold", "3/b", "grant", "3", "owner", owner))
	}
	g := newStreams(t, App{Lookback: 95}, many...)
	r, _ := g.open(t, owner, "6:0:0", "10.0.0.9")
	n := 0
	for {
		m := r.next(t)
		if m.event == "ready" {
			break
		}
		if m.event == "" {
			n++
		}
	}
	if n != len(many) {
		t.Fatalf("backlog %d of %d", n, len(many))
	}
}

// Events carry their block's time when the chain has it, scanned and live
// alike; without it, live events carry the time the bridge saw them.
func TestEventsBlockTimes(t *testing.T) {
	f := newStreamsAtTimes(t, map[int64]time.Time{10: time.Unix(1_700_000_010, 0), 120: time.Unix(1_700_000_120, 0)}, twoOwners...)
	c, _ := f.open(t, owner, "", "")
	b := c.backlog(t)
	if b[0].data.Height != 10 || b[0].data.Time != 1_700_000_010 || b[1].data.Time != 0 {
		t.Fatalf("scanned times %+v %+v", b[0].data, b[1].data)
	}
	f.add(121,
		at("HoldCaptured", 120, 0, 0, "hold", "3/a", "grant", "5", "owner", owner),
		at("HoldVoided", 121, 0, 0, "hold", "3/b", "grant", "3", "owner", owner),
	)
	live := c.take(t, 2)
	if live[0].data.Time != 1_700_000_120 || live[1].data.Time == 0 || live[1].data.Time == 1_700_000_120 {
		t.Fatalf("live times %+v %+v", live[0].data, live[1].data)
	}
}
