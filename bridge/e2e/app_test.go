//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gnolang/gno/tm2/pkg/sdk/auth"
	"github.com/gnolang/gno/tm2/pkg/std"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
	"behalf/bridge/internal/web"
)

// startApp serves the web app API in-process against the local stack.
func startApp(t *testing.T, e env) *pages {
	t.Helper()
	f, err := events.New(events.Config{IndexerWS: e.indexer, Blocks: events.RPCBlocks{RPC: e.c.RPC()}})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewUnstartedServer(nil)
	base := "http://" + hs.Listener.Addr().String()
	s, err := web.New(e.c, f, web.Config{
		BaseURL: base, Escrow: behalf, Gnoweb: gnoweb, ChainID: "dev", Namespace: ns,
		App:       &web.App{RPCPublic: getenv("BEHALF_RPC", "http://127.0.0.1:26657")},
		RateLimit: web.RateLimit{PerSecond: 100, Burst: 100},
		Logger:    slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	if err != nil {
		t.Fatal(err)
	}
	hs.Config.Handler = s.Handler()
	hs.Start()
	rctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(rctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; hs.Close() })
	return &pages{srv: s, url: base}
}

type grantList struct {
	Grants []struct {
		ID, Root, Parent string
		Depth            int
	}
}

func listGrants(t *testing.T, p *pages, owner string) grantList {
	t.Helper()
	code, body := p.get(t, "/api/grants?owner="+owner)
	var l grantList
	if code != 200 || json.Unmarshal([]byte(body), &l) != nil {
		t.Fatalf("grants: %d %s", code, body)
	}
	return l
}

// A fresh owner's grant and the child it delegates are listed as a tree
// once the indexer has them.
func TestAppGrantsAPI(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, time.Minute)
	p := startApp(t, e)
	owner := master(t, ctx, e)
	payee := freshKey(t).Key().String()
	gid, _, err := e.c.CallWith(ctx, owner, chain.TxOpts{Send: "2000000ugnot"}, behalf, "OpenGrant",
		freshKey(t).Key().String(), "account", "budget=2000000;max=1000000;sub_max=1000000;payees="+payee, "", "0")
	if err != nil {
		t.Fatal(err)
	}
	cid, _, err := e.c.Call(ctx, owner, behalf, "DelegateGrant", gid, freshKey(t).Key().String(), "account", "budget=500000;max=500000;payees="+payee)
	if err != nil {
		t.Fatal(err)
	}
	var l grantList
	waitFor(t, 20*time.Second, "grant tree listed", func() bool {
		l = listGrants(t, p, owner.Caller().String())
		return len(l.Grants) == 2
	})
	g, c := l.Grants[0], l.Grants[1]
	if g.ID != gid || g.Root != gid || g.Parent != "0" || g.Depth != 0 || c.ID != cid || c.Root != gid || c.Parent != gid || c.Depth != 1 {
		t.Fatalf("tree %+v", l)
	}
	code, body := p.get(t, "/api/grants/"+cid)
	var cg struct {
		Parent, Root int
		Free         int64
	}
	json.Unmarshal([]byte(body), &cg)
	if code != 200 || strconv.Itoa(cg.Parent) != gid || strconv.Itoa(cg.Root) != gid || cg.Free != 2000000 {
		t.Fatalf("child %s: %d %s", cid, code, body)
	}
	if code, body := p.get(t, "/api/sessions?account="+owner.Caller().String()); code != 200 || !strings.Contains(body, `"sessions":[]`) {
		t.Fatalf("sessions: %d %s", code, body)
	}
}

// dev-seed's grant (test1's root with a delegated child) shows its captured
// pay-1 hold and receipt, and its agent among test1's sessions.
func TestAppSeededGrant(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, time.Minute)
	p := startApp(t, e)
	l := listGrants(t, p, ns)
	hasChild := map[string]bool{}
	for _, g := range l.Grants {
		if g.Depth == 1 {
			hasChild[g.Parent] = true
		}
	}
	for _, g := range l.Grants {
		if g.Depth != 0 || !hasChild[g.ID] {
			continue
		}
		code, body := p.get(t, "/api/holds?grant="+g.ID)
		if code != 200 || !strings.Contains(body, `"key":"`+g.ID+`/pay-1"`) {
			continue
		}
		code, body = p.get(t, "/api/holds/"+g.ID+"/pay-1/receipt")
		if code != 200 || !strings.Contains(body, `"status":"captured"`) {
			t.Fatalf("receipt: %d %s", code, body)
		}
		raw, err := e.c.QEval(ctx, behalf, "GetGrant("+g.ID+")")
		if err != nil {
			t.Fatal(err)
		}
		var gg struct{ Agent string }
		json.Unmarshal([]byte(raw), &gg)
		code, body = p.get(t, "/api/sessions?account="+ns)
		if code != 200 || !strings.Contains(body, `"address":"`+gg.Agent+`"`) || strings.Contains(body, "mnemonic") {
			t.Fatalf("sessions: %d %s", code, body)
		}
		return
	}
	t.Fatalf("no seeded grant with a child and a pay-1 hold in %+v", l)
}

// TestOwnerGas measures each owner/approver tx the app signs and checks the
// /api/config gas table keeps at least a 10 % margin over it.
func TestOwnerGas(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 3*time.Minute)
	used := map[string]int64{}
	measure := func(name, hash string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		st, err := e.c.TxResult(ctx, hash)
		if err != nil || st == nil {
			t.Fatalf("%s: TxResult %v", name, err)
		}
		used[name] = max(used[name], st.GasUsed)
	}
	call := func(s chain.Signer, o chain.TxOpts, fn string, args ...string) string {
		t.Helper()
		res, hash, err := e.c.CallWith(ctx, s, o, behalf, fn, args...)
		measure(fn, hash, err)
		return res
	}
	big := chain.TxOpts{GasWanted: 80_000_000, GasFee: "1000000ugnot"}

	owner := master(t, ctx, e)
	appr := funded(t, ctx, e)
	key := freshKey(t)
	pub, _ := key.PubKey()
	limit, _ := std.ParseCoins("5000000ugnot")
	createMsg := auth.MsgCreateSession{Creator: owner.Caller(), SessionKey: pub, ExpiresAt: time.Now().Add(time.Hour).Unix(),
		AllowPaths: []string{"vm/exec:gno.land/r/" + ns}, SpendLimit: limit}
	_, hash, err := e.c.Broadcast(ctx, owner, big, createMsg)
	measure("CreateSession", hash, err)
	sess := key.AsSession(owner.Caller())

	payee := freshKey(t).Key().String()
	rules := "budget=5000000;max=2000000;approve_above=1000000;sub_max=1000000;payees=" + payee
	expires := strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10)
	var gid string
	for range 2 {
		o := big
		o.Send = "5000000ugnot"
		gid = call(owner, o, "OpenGrant", key.Key().String(), "session", rules, appr.Caller().String(), expires)
	}
	call(owner, big, "DelegateGrant", gid, freshKey(t).Key().String(), "account", "budget=500000;max=500000;payees="+payee)
	call(owner, big, "Withdraw", gid, "100000")

	ask := func() string {
		r, _, err := e.c.Call(ctx, sess, behalf, "Authorize", gid, payee, "1500000", token("big"), strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10), "")
		id, ok := strings.CutPrefix(r, "needs_approval:")
		if err != nil || !ok {
			t.Fatalf("Authorize %q %v", r, err)
		}
		return id
	}
	if r := call(appr, big, "Approve", ask()); r != "ok" {
		t.Fatalf("Approve %q", r)
	}
	if r := call(appr, big, "Reject", ask()); r != "ok" {
		t.Fatalf("Reject %q", r)
	}

	pid := token("short")
	dl := time.Now().Add(3 * time.Second).Unix()
	if r, _, err := e.c.Call(ctx, sess, behalf, "Authorize", gid, payee, "100000", pid, strconv.FormatInt(dl, 10), ""); err != nil || !strings.HasPrefix(r, "ok:") {
		t.Fatalf("Authorize %q %v", r, err)
	}
	waitFor(t, 30*time.Second, "hold deadline", func() bool { return time.Now().Unix() > dl+1 })
	if r := call(owner, big, "Reclaim", gid+"/"+pid); r != "ok" {
		t.Fatalf("Reclaim %q", r)
	}
	call(owner, big, "BindAP2", gid, strings.Repeat("ab", 32), strings.Repeat("cd", 32))
	call(owner, big, "RevokeGrant", gid)
	_, hash, err = e.c.Broadcast(ctx, owner, big, auth.MsgRevokeSession{Creator: owner.Caller(), SessionKey: pub})
	measure("RevokeSession", hash, err)

	names := make([]string, 0, len(used))
	for n := range used {
		names = append(names, n)
	}
	sort.Strings(names)
	table := web.GasTable()
	for _, n := range names {
		g, ok := table[n]
		t.Logf("gas %-14s used %9d  wanted %9d  fee %6d ugnot", n, used[n], g.Wanted, g.Fee)
		if !ok || used[n]*11/10 > g.Wanted {
			t.Errorf("%s: gasUsed %d leaves under 10%% margin to wanted %d: re-measure and update web.gasWanted", n, used[n], g.Wanted)
		}
	}
}
