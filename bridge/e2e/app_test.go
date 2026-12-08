//go:build e2e

package e2e

import (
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

// dev-seed's keys (scripts/dev-seed.sh): the seeded grant's agent and approver.
const (
	seedAgent    = "g12573mg0ckcxnsw6uc8vf8hstj4wzm32kng3ptn"
	seedApprover = "g1ge87r9lhagxla7peluxj3t6gax4lttp2jgplf8"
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
	t.Cleanup(hs.Close)
	return &pages{srv: s, url: base}
}

// After dev-seed, test1's grants include the seeded root and the child its
// agent delegated.
func TestAppGrantsAPI(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, time.Minute)
	p := startApp(t, e)
	code, body := p.get(t, "/api/grants?owner="+ns)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	var list struct {
		Grants []struct {
			ID, Root, Parent string
			Depth            int
		}
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatal(err)
	}
	children := map[string][]string{}
	for _, g := range list.Grants {
		children[g.Parent] = append(children[g.Parent], g.ID)
	}
	found := false
	for _, g := range list.Grants {
		if g.Depth != 0 {
			continue
		}
		raw, err := e.c.QEval(ctx, behalf, "GetGrant("+g.ID+")")
		if err != nil {
			t.Fatal(err)
		}
		var gg struct{ Agent, Approver, Owner string }
		json.Unmarshal([]byte(raw), &gg)
		if gg.Owner != ns {
			t.Fatalf("grant %s owner %s", g.ID, gg.Owner)
		}
		if gg.Agent != seedAgent || gg.Approver != seedApprover || len(children[g.ID]) == 0 {
			continue
		}
		found = true
		c := children[g.ID][0]
		code, body := p.get(t, "/api/grants/"+c)
		var cg struct {
			Parent, Root int
			Free         int64
		}
		json.Unmarshal([]byte(body), &cg)
		if code != 200 || strconv.Itoa(cg.Parent) != g.ID || strconv.Itoa(cg.Root) != g.ID {
			t.Fatalf("child %s: %d %s", c, code, body)
		}
		code, body = p.get(t, "/api/holds?grant="+g.ID)
		if code != 200 || !strings.Contains(body, `"key":"`+g.ID+`/pay-1"`) {
			t.Fatalf("holds: %d %s", code, body)
		}
		code, body = p.get(t, "/api/holds/"+g.ID+"/pay-1/receipt")
		if code != 200 || !strings.Contains(body, `"status":"captured"`) {
			t.Fatalf("receipt: %d %s", code, body)
		}
	}
	if !found {
		t.Fatalf("no seeded grant with a child in %s", body)
	}
	code, body = p.get(t, "/api/sessions?account="+ns)
	if code != 200 || !strings.Contains(body, `"address":"`+seedAgent+`"`) || strings.Contains(body, "mnemonic") {
		t.Fatalf("sessions: %d %s", code, body)
	}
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
	call(owner, big, "DelegateGrant", gid, freshKey(t).Key().String(), "budget=500000;max=500000;payees="+payee)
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
			t.Errorf("%s: gasUsed %d leaves under 10%% margin to wanted %d: re-measure and update web.GasTable", n, used[n], g.Wanted)
		}
	}
}
