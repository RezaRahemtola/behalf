package events

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const pkgA = "gno.land/r/test/a"

// fakeChain is an in-memory chain whose blocks hold gno events.
type fakeChain struct {
	mu     sync.Mutex
	blocks [][]Event // blocks[h-1]
	subs   []chan int64
	reads  int // Events calls
}

func (c *fakeChain) Head(context.Context) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return int64(len(c.blocks)), nil
}

func (c *fakeChain) Events(_ context.Context, h int64) ([]Event, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	if h < 1 || h > int64(len(c.blocks)) {
		return nil, fmt.Errorf("no block %d", h)
	}
	return c.blocks[h-1], nil
}

func (c *fakeChain) block(h int64) []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.blocks[h-1]
}

// produce appends a block: every third block carries a tx with a matching
// event behind a foreign one, plus a non-matching tx.
func (c *fakeChain) produce() {
	c.mu.Lock()
	h := int64(len(c.blocks) + 1)
	var evs []Event
	if h%3 == 0 {
		hash := fmt.Sprintf("tx-%d-0", h)
		evs = append(evs,
			Event{Type: "Other", PkgPath: "gno.land/r/test/b", TxHash: hash, Height: h, Index: 0},
			Event{Type: "Want", PkgPath: pkgA, Attrs: map[string]string{"n": fmt.Sprint(h)}, TxHash: hash, Height: h, Index: 1},
			Event{Type: "Skip", PkgPath: pkgA, TxHash: hash, Height: h, Index: 2},
		)
		hash = fmt.Sprintf("tx-%d-1", h)
		evs = append(evs, Event{Type: "Skip", PkgPath: pkgA, TxHash: hash, Height: h, TxIndex: 1, Index: 0})
	}
	c.blocks = append(c.blocks, evs)
	subs := append([]chan int64(nil), c.subs...)
	c.mu.Unlock()
	for _, s := range subs {
		select {
		case s <- h:
		default:
		}
	}
}

func (c *fakeChain) watch() chan int64 {
	ch := make(chan int64, 1024)
	c.mu.Lock()
	c.subs = append(c.subs, ch)
	c.mu.Unlock()
	return ch
}

func (c *fakeChain) want(from int64) map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := map[string]bool{}
	for _, b := range c.blocks[from-1:] {
		for _, e := range b {
			if e.PkgPath == pkgA && e.Type == "Want" {
				w[e.Key()] = true
			}
		}
	}
	return w
}

// fakeIndexer serves graphql-transport-ws: block heartbeats and txs with a
// GnoEvent of the subscribed package. Txs may be sent after the heartbeat of
// their block, as with the real indexer.
type fakeIndexer struct {
	chain *fakeChain
	mu    sync.Mutex
	conns map[*websocket.Conn]bool
	down  bool  // refuse connections
	mute  bool  // accept but send nothing
	lag   int64 // txs of block h are sent with the heartbeat of h+lag
	srv   *httptest.Server

	wsConns, queries int
}

var rangeRE = regexp.MustCompile(`block_height:\{gt:(-?\d+), lt:(\d+)\}`)

// query serves latestBlockHeight and unfiltered getTransactions ranges.
func (f *fakeIndexer) query(w http.ResponseWriter, r *http.Request) {
	var req struct{ Query string }
	json.NewDecoder(r.Body).Decode(&req)
	head, _ := f.chain.Head(r.Context())
	if req.Query == "{ latestBlockHeight }" {
		fmt.Fprintf(w, `{"data":{"latestBlockHeight":%d}}`, head)
		return
	}
	m := rangeRE.FindStringSubmatch(req.Query)
	if m == nil || strings.Contains(req.Query, "GnoEvent:{") {
		http.Error(w, "bad query", 400)
		return
	}
	gt, _ := strconv.ParseInt(m[1], 10, 64)
	lt, _ := strconv.ParseInt(m[2], 10, 64)
	txs := []json.RawMessage{}
	for h := gt + 1; h < lt && h <= head; h++ {
		for _, tx := range groupTxs(f.chain.block(h)) {
			var p struct {
				Data struct{ GetTransactions json.RawMessage }
			}
			json.Unmarshal(txJSON(tx), &p)
			txs = append(txs, p.Data.GetTransactions)
		}
	}
	json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"getTransactions": txs}})
}

func (f *fakeIndexer) counts() (ws, queries int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.wsConns, f.queries
}

func newFakeIndexer(t *testing.T, c *fakeChain) *fakeIndexer {
	f := &fakeIndexer{chain: c, conns: map[*websocket.Conn]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIndexer) url() string {
	return "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/graphql/query"
}

func (f *fakeIndexer) set(down, mute bool) {
	f.mu.Lock()
	f.down, f.mute = down, mute
	conns := f.conns
	f.conns = map[*websocket.Conn]bool{}
	f.mu.Unlock()
	if down || mute {
		for c := range conns {
			c.Close()
		}
	}
}

func (f *fakeIndexer) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	down, mute := f.down, f.mute
	f.wsConns += map[bool]int{true: 1}[websocket.IsWebSocketUpgrade(r)]
	f.queries += map[bool]int{true: 1}[r.Method == http.MethodPost]
	f.mu.Unlock()
	if down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodPost {
		f.query(w, r)
		return
	}
	up := websocket.Upgrader{Subprotocols: []string{"graphql-transport-ws"}}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	f.mu.Lock()
	f.conns[conn] = true
	f.mu.Unlock()

	var wmu sync.Mutex
	send := func(m wsMsg) error {
		wmu.Lock()
		defer wmu.Unlock()
		return conn.WriteJSON(m)
	}
	var m wsMsg
	if conn.ReadJSON(&m) != nil || m.Type != "connection_init" {
		return
	}
	send(wsMsg{Type: "connection_ack"})
	for i := 0; i < 2; i++ {
		if conn.ReadJSON(&m) != nil || m.Type != "subscribe" {
			return
		}
		var p struct{ Query string }
		json.Unmarshal(m.Payload, &p)
		if m.ID == idTx && p.Query != txQuery {
			return
		}
	}
	if mute {
		conn.ReadMessage()
		return
	}
	blocks := f.chain.watch()
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				conn.Close()
				return
			}
		}
	}()
	send(wsMsg{Type: "ping"})
	for h := range blocks {
		bp, _ := json.Marshal(map[string]any{"data": map[string]any{"getBlocks": map[string]any{"height": h}}})
		if send(wsMsg{ID: idBlock, Type: "next", Payload: bp}) != nil {
			return
		}
		th := h - f.lag
		if th < 1 {
			continue
		}
		for _, tx := range groupTxs(f.chain.block(th)) {
			if send(wsMsg{ID: idTx, Type: "next", Payload: txJSON(tx)}) != nil {
				return
			}
		}
	}
}

func groupTxs(evs []Event) [][]Event {
	var txs [][]Event
	for _, e := range evs {
		if len(txs) == 0 || txs[len(txs)-1][0].TxHash != e.TxHash {
			txs = append(txs, nil)
		}
		txs[len(txs)-1] = append(txs[len(txs)-1], e)
	}
	return txs
}

func hasPkg(tx []Event, pkg string) bool {
	for _, e := range tx {
		if e.PkgPath == pkg {
			return true
		}
	}
	return false
}

func txJSON(tx []Event) json.RawMessage {
	var evs []map[string]any
	for _, e := range tx {
		var attrs []map[string]string
		for k, v := range e.Attrs {
			attrs = append(attrs, map[string]string{"key": k, "value": v})
		}
		evs = append(evs, map[string]any{"__typename": "GnoEvent", "type": e.Type, "pkg_path": e.PkgPath, "attrs": attrs})
	}
	b, _ := json.Marshal(map[string]any{"data": map[string]any{"getTransactions": map[string]any{
		"hash": tx[0].TxHash, "index": tx[0].TxIndex, "block_height": tx[0].Height,
		"response": map[string]any{"events": evs},
	}}})
	return b
}

type collector struct {
	mu    sync.Mutex
	count map[string]int
	order []Event
}

func collect(ch <-chan Event) *collector {
	c := &collector{count: map[string]int{}}
	go func() {
		for e := range ch {
			c.mu.Lock()
			c.count[e.Key()]++
			c.order = append(c.order, e)
			c.mu.Unlock()
		}
	}()
	return c
}

func (c *collector) n() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.count)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (c *collector) check(t *testing.T, want map[string]bool) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, n := range c.count {
		if !want[k] {
			t.Errorf("unexpected event %s", k)
		}
		if n != 1 {
			t.Errorf("event %s delivered %d times", k, n)
		}
	}
	for k := range want {
		if c.count[k] == 0 {
			t.Errorf("missed event %s", k)
		}
	}
	for _, e := range c.order {
		if e.Type != "Want" || e.PkgPath != pkgA || e.Index != 1 || e.Attrs["n"] != fmt.Sprint(e.Height) {
			t.Errorf("bad event %+v", e)
		}
	}
}

func testFeed(t *testing.T, ws string, c *fakeChain, from int64) *Feed {
	f, err := New(Config{
		IndexerWS: ws, Blocks: c, FromHeight: from,
		PollInterval: 5 * time.Millisecond, RetryInterval: 50 * time.Millisecond, StallTimeout: 300 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// producer adds a block every 3ms until stopped.
func producer(c *fakeChain) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			case <-time.After(3 * time.Millisecond):
				c.produce()
			}
		}
	}()
	return func() { close(done); wg.Wait() }
}

func TestSubscribeWSDropFallsBackToPolling(t *testing.T) {
	c := &fakeChain{}
	for i := 0; i < 30; i++ {
		c.produce()
	}
	idx := newFakeIndexer(t, c)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := testFeed(t, idx.url(), c, 5).Subscribe(ctx, pkgA, []string{"Want"})
	if err != nil {
		t.Fatal(err)
	}
	col := collect(ch)
	stop := producer(c)

	waitFor(t, "backfill + live events", func() bool { return col.n() >= 20 })
	idx.set(true, false) // WS killed mid-stream, reconnects refused
	n := col.n()
	waitFor(t, "polled events", func() bool { return col.n() >= n+10 })
	idx.set(false, false)
	n = col.n()
	waitFor(t, "events after reconnect", func() bool { return col.n() >= n+10 })
	idx.set(false, true) // stalls: connected but silent
	n = col.n()
	waitFor(t, "events after stall", func() bool { return col.n() >= n+10 })
	idx.set(false, false)
	n = col.n()
	waitFor(t, "events after second reconnect", func() bool { return col.n() >= n+10 })

	stop()
	want := c.want(5)
	waitFor(t, "all events", func() bool { return col.n() >= len(want) })
	time.Sleep(100 * time.Millisecond)
	col.check(t, want)
}

func TestSubscribePollOnly(t *testing.T) {
	c := &fakeChain{}
	for i := 0; i < 10; i++ {
		c.produce()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := testFeed(t, "", c, 0).Subscribe(ctx, pkgA, []string{"Want"})
	if err != nil {
		t.Fatal(err)
	}
	col := collect(ch)
	stop := producer(c)
	waitFor(t, "events", func() bool { return col.n() >= 10 })
	stop()
	want := c.want(11)
	waitFor(t, "all events", func() bool { return col.n() >= len(want) })
	time.Sleep(50 * time.Millisecond)
	col.check(t, want)
}

func TestSubscribeClosesOnCancel(t *testing.T) {
	c := &fakeChain{}
	c.produce()
	idx := newFakeIndexer(t, c)
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := testFeed(t, idx.url(), c, 1).Subscribe(ctx, pkgA, nil)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case _, ok := <-ch:
		for ok {
			_, ok = <-ch
		}
	case <-time.After(5 * time.Second):
		t.Fatal("channel not closed")
	}
}

func TestHistoryQuery(t *testing.T) {
	q := historyQuery(newMatcher(pkgA, []string{"A"}), 3, 9)
	if !strings.Contains(q, `GnoEvent:{pkg_path:{eq:"gno.land/r/test/a"}, type:{eq:"A"}}`) || !strings.Contains(q, "success:{eq:true}") ||
		!strings.Contains(q, "block_height:{gt:2, lt:10}") {
		t.Fatal(q)
	}
	q = historyQuery(newMatcher(pkgA, []string{"A", `B"`}), 1, 1)
	if !strings.Contains(q, `_or:[{type:{eq:"A"}},{type:{eq:"B\""}}]`) {
		t.Fatal(q)
	}
	if q = historyQuery(matcher{}, 1, 1); strings.Contains(q, "GnoEvent:{") {
		t.Fatal(q)
	}
}

// TestSubscribeTxStreamLagging drops a WebSocket whose tx items trail the
// block heartbeats by more than resumeMargin: the poll must resume from the
// last streamed tx, not from the heartbeat.
func TestSubscribeTxStreamLagging(t *testing.T) {
	c := &fakeChain{}
	for i := 0; i < 5; i++ {
		c.produce()
	}
	idx := newFakeIndexer(t, c)
	idx.lag = 3 * resumeMargin
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := testFeed(t, idx.url(), c, 1).Subscribe(ctx, pkgA, []string{"Want"})
	if err != nil {
		t.Fatal(err)
	}
	col := collect(ch)
	for i := 0; i < 3*int(idx.lag)+30; i++ {
		c.produce()
		time.Sleep(time.Millisecond)
	}
	waitFor(t, "lagging live events", func() bool { return col.n() >= 15 })
	idx.set(true, false)
	want := c.want(1)
	waitFor(t, "all events", func() bool { return col.n() >= len(want) })
	time.Sleep(50 * time.Millisecond)
	col.check(t, want)
}
