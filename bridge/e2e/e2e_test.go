//go:build e2e

// Package e2e runs the bridge's chain client and event feed against the local
// stack (make e2e: gnodev + tx-indexer + dev seed).
package e2e

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/bip39"
	"github.com/gnolang/gno/tm2/pkg/sdk/auth"
	"github.com/gnolang/gno/tm2/pkg/sdk/bank"
	"github.com/gnolang/gno/tm2/pkg/std"
)

const (
	ns     = "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"
	behalf = "gno.land/r/" + ns + "/behalf/v0"
	echo   = "gno.land/r/" + ns + "/agents/echo/v0"
	// gnodev's default deployer; its mnemonic is public in the gno repo.
	test1Mnemonic = "source bonus chronic canvas draft south burst lottery vacant surface solve popular case indicate oppose farm nothing bullet exhibit title speed wink action roast"
)

type env struct {
	c       *chain.Client
	test1   chain.Signer
	indexer string
}

func setup(t *testing.T) env {
	t.Helper()
	if os.Getenv("BEHALF_E2E") != "1" {
		t.Skip("BEHALF_E2E!=1 (run make e2e)")
	}
	rpc := getenv("BEHALF_RPC", "http://127.0.0.1:26657")
	c, err := chain.New(rpc, getenv("BEHALF_CHAIN_ID", "dev"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	s, err := chain.MnemonicSigner(test1Mnemonic)
	if err != nil {
		t.Fatal(err)
	}
	if s.Caller().String() != ns {
		t.Fatalf("test1 is %s", s.Caller())
	}
	return env{c: c, test1: s, indexer: getenv("BEHALF_INDEXER_WS", "ws://127.0.0.1:8546/graphql/query")}
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func ctxT(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func token(prefix string) string {
	b := make([]byte, 6)
	rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func freshKey(t *testing.T) chain.Signer {
	t.Helper()
	entropy, _ := bip39.NewEntropy(256)
	m, _ := bip39.NewMnemonic(entropy)
	s, err := chain.MnemonicSigner(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// master is a fresh account funded by test1, for tests that create sessions:
// an account holds at most 16 sessions, expired ones included, and test1's
// slots would run out over a run.
func master(t *testing.T, ctx context.Context, e env) chain.Signer {
	t.Helper()
	k := freshKey(t)
	amt, _ := std.ParseCoins("50000000ugnot")
	if _, _, err := e.c.Broadcast(ctx, e.test1, chain.TxOpts{}, bank.MsgSend{FromAddress: e.test1.Caller(), ToAddress: k.Caller(), Amount: amt}); err != nil {
		t.Fatalf("fund master: %v", err)
	}
	return k
}

// newSession registers key as a session of master, limited to the namespace.
func newSession(t *testing.T, ctx context.Context, c *chain.Client, master, key chain.Signer) chain.Signer {
	t.Helper()
	pub, err := key.PubKey()
	if err != nil {
		t.Fatal(err)
	}
	limit, _ := std.ParseCoins("5000000ugnot")
	msg := auth.MsgCreateSession{
		Creator: master.Caller(), SessionKey: pub, ExpiresAt: time.Now().Add(time.Hour).Unix(),
		AllowPaths: []string{"vm/exec:gno.land/r/" + ns}, SpendLimit: limit,
	}
	if _, _, err := c.Broadcast(ctx, master, chain.TxOpts{}, msg); err != nil {
		t.Fatalf("create session: %v", err)
	}
	return key.AsSession(master.Caller())
}

func TestCallEchoPlainKey(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, time.Minute)
	id := token("e2e-plain")
	res, hash, err := e.c.Call(ctx, e.test1, echo, "SubmitTask", id, "echo", "ctx-e2e", "hello bridge")
	if err != nil {
		t.Fatal(err)
	}
	if hash == "" || !strings.Contains(res, `"TASK_STATE_COMPLETED"`) || !strings.Contains(res, `"`+id+`"`) {
		t.Fatalf("hash %q res %s", hash, res)
	}
	got, err := e.c.QEvalCall(ctx, echo, "GetTaskStatus", id)
	if err != nil || got != res {
		t.Fatalf("qeval %q, %v; want %s", got, err, res)
	}
	st, err := e.c.TxResult(ctx, hash)
	if err != nil || st == nil || st.Err != nil || st.Height == 0 {
		t.Fatalf("TxResult %s: %+v, %v", hash, st, err)
	}
	if v, _ := chain.First(string(st.Data)); v != res {
		t.Fatalf("TxResult data %q", st.Data)
	}
	if st, err := e.c.TxResult(ctx, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="); st != nil || err != nil {
		t.Fatalf("unknown hash: %+v, %v", st, err)
	}
	page, err := e.c.Render(ctx, echo, "task/"+id)
	if err != nil || !strings.Contains(page, "hello bridge") {
		t.Fatalf("render %q, %v", page, err)
	}
	if r, _, err := e.c.Call(ctx, e.test1, echo, "SubmitTask", id, "nope", "ctx-e2e", "x"); err != nil || r != "bad_request" {
		t.Fatalf("bad skill: %q, %v", r, err)
	}
}

func TestCallEchoSessionKey(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, time.Minute)
	key := freshKey(t)
	m := master(t, ctx, e)
	sess := newSession(t, ctx, e.c, m, key)
	if sess.Caller() != m.Caller() || sess.Key() != key.Key() {
		t.Fatalf("session caller %s key %s", sess.Caller(), sess.Key())
	}
	id := token("e2e-sess")
	res, hash, err := e.c.Call(ctx, sess, echo, "SubmitTask", id, "echo", "ctx-e2e", "hello session")
	if err != nil {
		t.Fatal(err)
	}
	// echo records the session key itself as the task's client.
	if hash == "" || !strings.Contains(res, `"TASK_STATE_COMPLETED"`) || !strings.Contains(res, key.Key().String()) {
		t.Fatalf("hash %q res %s", hash, res)
	}
	// Sequence tracking: consecutive session txs.
	for i := 0; i < 2; i++ {
		if _, _, err := e.c.Call(ctx, sess, echo, "SubmitTask", token("e2e-seq"), "echo", "ctx-e2e", "again"); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	// A session key cannot open grants (owner-only, non-session).
	_, _, err = e.c.CallWith(ctx, sess, chain.TxOpts{}, behalf, "OpenGrant", key.Key().String(), "session", "budget=1", ns, "0")
	var txErr *chain.TxError
	if !errors.As(err, &txErr) || txErr.Hash == "" {
		t.Fatalf("want TxError, got %v", err)
	}
}

// openGrant opens a fresh grant owned by owner and returns its id and tx hash.
func openGrant(t *testing.T, ctx context.Context, e env, owner chain.Signer, agent crypto.Address) (string, string) {
	t.Helper()
	payee, approver := freshKey(t).Key(), freshKey(t).Key()
	rules := fmt.Sprintf("budget=2000000;max=1000000;payees=%s", payee)
	exp := strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10)
	id, hash, err := e.c.CallWith(ctx, owner, chain.TxOpts{Send: "2000000ugnot"}, behalf, "OpenGrant",
		agent.String(), "session", rules, approver.String(), exp)
	if err != nil {
		t.Fatalf("OpenGrant: %v", err)
	}
	return id, hash
}

func feed(t *testing.T, e env, ws string, from int64, log *slog.Logger) *events.Feed {
	t.Helper()
	f, err := events.New(events.Config{
		IndexerWS: ws, Blocks: events.RPCBlocks{RPC: e.c.RPC()}, FromHeight: from,
		PollInterval: 300 * time.Millisecond, RetryInterval: 2 * time.Second, StallTimeout: 10 * time.Second,
		Logger: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func next(t *testing.T, ch <-chan events.Event, d time.Duration) events.Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("feed closed")
		}
		return ev
	case <-time.After(d):
		t.Fatal("no event")
	}
	return events.Event{}
}

func TestSubscribeSeesGrantOpened(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 2*time.Minute)
	key := freshKey(t)
	m := master(t, ctx, e)
	sess := newSession(t, ctx, e.c, m, key)

	ch, err := feed(t, e, e.indexer, 0, nil).Subscribe(ctx, behalf, []string{"GrantOpened", "HoldAuthorized"})
	if err != nil {
		t.Fatal(err)
	}
	gid, ghash := openGrant(t, ctx, e, m, key.Key())
	payee := freshKey(t).Key()
	// The grant's payee allowlist holds another address: refused, no event.
	pid := token("pay")
	deadline := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	if r, _, err := e.c.Call(ctx, sess, behalf, "Authorize", gid, payee.String(), "100000", pid, deadline, ""); err != nil || r != "payee_not_allowed" {
		t.Fatalf("Authorize foreign payee: %q, %v", r, err)
	}

	ev := next(t, ch, 30*time.Second)
	if ev.Type != "GrantOpened" || ev.Attrs["id"] != gid || ev.TxHash != ghash || ev.PkgPath != behalf || ev.Attrs["agent"] != key.Key().String() {
		t.Fatalf("event %+v, want GrantOpened %s tx %s", ev, gid, ghash)
	}
	// Same event as the node reports it: indexer and RPC agree on the key.
	polled, err := events.RPCBlocks{RPC: e.c.RPC()}.Events(ctx, ev.Height)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range polled {
		found = found || (p.Key() == ev.Key() && p.Type == ev.Type && p.Attrs["id"] == gid)
	}
	if !found {
		t.Fatalf("indexer event %s not at the same index over RPC: %+v", ev.Key(), polled)
	}
}

func TestSubscribeSessionHold(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 2*time.Minute)
	key := freshKey(t)
	m := master(t, ctx, e)
	sess := newSession(t, ctx, e.c, m, key)
	payee := freshKey(t).Key()
	exp := strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10)
	gid, _, err := e.c.CallWith(ctx, m, chain.TxOpts{Send: "2000000ugnot"}, behalf, "OpenGrant",
		key.Key().String(), "session", "budget=2000000;max=1000000;payees="+payee.String(), freshKey(t).Key().String(), exp)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := feed(t, e, e.indexer, 0, nil).Subscribe(ctx, behalf, []string{"HoldAuthorized"})
	if err != nil {
		t.Fatal(err)
	}
	pid := token("pay")
	deadline := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	res, hash, err := e.c.Call(ctx, sess, behalf, "Authorize", gid, payee.String(), "100000", pid, deadline, "")
	if err != nil || res != "ok:"+gid+"/"+pid {
		t.Fatalf("Authorize: %q, %v", res, err)
	}
	ev := next(t, ch, 30*time.Second)
	if ev.Type != "HoldAuthorized" || ev.TxHash != hash || ev.Attrs["hold"] != gid+"/"+pid {
		t.Fatalf("event %+v", ev)
	}
}

// proxy forwards TCP to target until killed; it can be restarted on the
// same address.
type proxy struct {
	addr, target string
	mu           sync.Mutex
	ln           net.Listener
	conns        map[net.Conn]bool
}

func newProxy(t *testing.T, target string) *proxy {
	p := &proxy{target: target, conns: map[net.Conn]bool{}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p.addr = ln.Addr().String()
	p.serve(ln)
	t.Cleanup(p.kill)
	return p
}

func (p *proxy) serve(ln net.Listener) {
	p.mu.Lock()
	p.ln = ln
	p.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			u, err := net.Dial("tcp", p.target)
			if err != nil {
				c.Close()
				continue
			}
			p.mu.Lock()
			p.conns[c], p.conns[u] = true, true
			p.mu.Unlock()
			go func() { io.Copy(u, c); u.Close() }()
			go func() { io.Copy(c, u); c.Close() }()
		}
	}()
}

// kill closes the listener and every open connection.
func (p *proxy) kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		p.ln.Close()
		p.ln = nil
	}
	for c := range p.conns {
		c.Close()
	}
	p.conns = map[net.Conn]bool{}
}

func (p *proxy) restart(t *testing.T) {
	ln, err := net.Listen("tcp", p.addr)
	if err != nil {
		t.Fatal(err)
	}
	p.serve(ln)
}

// logCount counts feed log records by message.
type logCount struct {
	mu sync.Mutex
	n  map[string]int
}

func (l *logCount) Enabled(context.Context, slog.Level) bool { return true }
func (l *logCount) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	l.n[r.Message]++
	l.mu.Unlock()
	return nil
}
func (l *logCount) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logCount) WithGroup(string) slog.Handler      { return l }
func (l *logCount) get(m string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.n[m]
}

// TestSubscribeIndexerDrop kills the indexer WebSocket mid-stream: the block
// poll fallback must deliver the events of the outage, and the reconnected
// stream the rest, each exactly once (review focus #2).
func TestSubscribeIndexerDrop(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 3*time.Minute)
	u := strings.TrimPrefix(e.indexer, "ws://")
	host, path, _ := strings.Cut(u, "/")
	px := newProxy(t, host)
	logs := &logCount{n: map[string]int{}}

	head, err := e.c.Height(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := feed(t, e, "ws://"+px.addr+"/"+path, head+1, slog.New(logs)).Subscribe(ctx, behalf, []string{"GrantOpened"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	var mu sync.Mutex
	go func() {
		for ev := range ch {
			mu.Lock()
			got[ev.Attrs["id"]]++
			mu.Unlock()
		}
	}()
	waitUntil := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(45 * time.Second); !cond(); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timeout: %s (got %v)", what, got)
			}
		}
	}
	has := func(ids ...string) func() bool {
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			for _, id := range ids {
				if got[id] == 0 {
					return false
				}
			}
			return true
		}
	}
	var want []string
	open := func() string {
		id, _ := openGrant(t, ctx, e, e.test1, freshKey(t).Key())
		want = append(want, id)
		return id
	}

	waitUntil("stream live", func() bool { return logs.get("indexer stream live") >= 1 })
	a, b := open(), open()
	waitUntil("live events", has(a, b))

	// Kill right after a commit: the indexer has not pushed this tx yet.
	c := open()
	px.kill()
	d := open()
	waitUntil("polled events", has(c, d))
	if logs.get("indexer stream down, polling") < 1 {
		t.Fatal("feed never fell back to polling")
	}

	px.restart(t)
	waitUntil("stream back", func() bool { return logs.get("indexer stream live") >= 2 })
	f := open()
	waitUntil("events after reconnect", has(f))

	time.Sleep(3 * time.Second)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != len(want) {
		t.Errorf("got grants %v, want %v", got, want)
	}
	for _, id := range want {
		if got[id] != 1 {
			t.Errorf("grant %s delivered %d times", id, got[id])
		}
	}
}
