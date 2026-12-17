//go:build e2e

package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/sdk/auth"
	"github.com/gnolang/gno/tm2/pkg/std"
	x402http "github.com/x402-foundation/x402/go/v2/http"

	"behalf/bridge/internal/a2a"
	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/demoagent"
	"behalf/bridge/internal/events"
	"behalf/bridge/internal/infer"
	"behalf/bridge/internal/session"
	"behalf/bridge/internal/web"
)

// demoStack is behalfd as `demo.enabled` runs it, in-process: a managed
// client bound through the app API, the paid inference service and the web
// app with the demo agent.
type demoStack struct {
	url   string
	agent string // the managed agent's session address from owner
}

// startDemo binds the agent for owner; with open, any owner may bind it.
func startDemo(t *testing.T, e env, owner chain.Signer, seller, mallory, llmURL string, open bool) *demoStack {
	t.Helper()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	f, err := events.New(events.Config{
		IndexerWS: e.indexer, Blocks: events.RPCBlocks{RPC: e.c.RPC()},
		PollInterval: 300 * time.Millisecond, RetryInterval: 2 * time.Second, StallTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewUnstartedServer(nil)
	base := "http://" + hs.Listener.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	srv, err := a2a.New(ctx, e.c, f, a2a.Config{
		BaseURL: base, ChainID: "dev", Escrow: behalf,
		Agents:       []a2a.AgentConfig{{Name: "inference", Realm: inference, Kind: a2a.KindRealm, Paid: true, PayURL: base + "/pay/inference"}},
		Clients:      []a2a.ClientConfig{{Name: "app-agent", TokenHash: sha256.Sum256([]byte(bearerToken("app-agent"))), Managed: true}},
		PollInterval: 500 * time.Millisecond, ResolveTimeout: 30 * time.Second, Logger: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, key, _ := ed25519.GenerateKey(nil)
	svc, err := infer.New(infer.Config{
		Agent: "inference", Realm: inference, Escrow: behalf, Network: "gno:dev", Chain: e.c, Operator: e.test1,
		ReceiptKey: key, LLM: &infer.OpenAI{BaseURL: llmURL + "/v1", Model: "fake"},
		Facilitator: x402http.NewHTTPFacilitatorClient(&x402http.FacilitatorConfig{URL: facilitatorURL()}),
		ResultURL:   base + "/pay/inference", Inputs: srv, Logger: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := session.NewManager(session.ManagerConfig{
		Chain: e.c, ChainID: "dev", Namespace: ns, SpendLimit: 5_000_000,
		Agents: []session.ManagedAgent{{Name: "app-agent", Label: "Behalf demo agent", File: filepath.Join(t.TempDir(), "app-agent.json"),
			Owners: []string{owner.Caller().String()}, PerOwner: true, OwnersOnly: !open}},
		Bind: srv.BindKey, Logger: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	demo, err := demoagent.New(demoagent.Config{
		Client: "app-agent", Escrow: behalf, InferenceAgent: "inference", InferenceRealm: inference,
		Payee: seller, Injection: mallory, Owners: []string{owner.Caller().String()}, Open: open, MinHoldWindow: infer.MinHoldWindow(infer.DefaultLLMTimeout),
		Chain: e.c, A2A: srv, Infer: svc, Signers: mgr,
	})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := web.New(e.c, f, web.Config{
		BaseURL: base, Escrow: behalf, Gnoweb: gnoweb, ChainID: "dev", Namespace: ns, AgentsRealm: "gno.land/r/" + ns + "/agents/v0",
		App:       &web.App{RPCPublic: getenv("BEHALF_RPC", "http://127.0.0.1:26657")},
		RateLimit: web.RateLimit{PerSecond: 100, Burst: 100},
		Agents:    []web.RealmAgent{{Name: "inference", Realm: inference, Paid: true}},
		Cards: func(n string) any {
			if c := srv.Card(n); c != nil {
				return c
			}
			return nil
		},
		BridgeAgents: mgr, Demo: demo, Logger: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/pay/inference/", http.StripPrefix("/pay/inference", svc.Handler()))
	pages.Register(mux)
	mux.Handle("/", srv.Handler())
	hs.Config.Handler = mux
	hs.Start()
	done := make(chan struct{}, 2)
	go func() { srv.Run(ctx); done <- struct{}{} }()
	go func() { pages.Run(ctx); done <- struct{}{} }()
	t.Cleanup(func() { cancel(); <-done; <-done; hs.Close() })

	return &demoStack{url: base, agent: bindDemo(t, e, base, owner)}
}

// bindDemo gives the demo agent a session of owner, as the app does, and
// returns its address.
func bindDemo(t *testing.T, e env, base string, owner chain.Signer) string {
	t.Helper()
	code, body := postJSON(t, base, "/api/sessions/prepare", `{"agent":"app-agent","master":"`+owner.Caller().String()+`","ttlSeconds":3600}`)
	if code != 200 {
		t.Fatalf("prepare %d %s", code, body)
	}
	var p struct {
		Address, PubKey, SpendLimit string
		AllowPaths                  []string
		ExpiresAt                   int64
	}
	json.Unmarshal([]byte(body), &p)
	pub, err := crypto.PubKeyFromBech32(p.PubKey)
	if err != nil {
		t.Fatal(err)
	}
	limit, _ := std.ParseCoins(p.SpendLimit)
	ctxB := ctxT(t, time.Minute)
	if _, _, err := e.c.Broadcast(ctxB, owner, chain.TxOpts{}, auth.MsgCreateSession{Creator: owner.Caller(), SessionKey: pub, ExpiresAt: p.ExpiresAt, AllowPaths: p.AllowPaths, SpendLimit: limit}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if code, body := postJSON(t, base, "/api/sessions/commit", `{"agent":"app-agent","address":"`+p.Address+`"}`); code != 200 {
		t.Fatalf("commit %d %s", code, body)
	}
	return p.Address
}

// The demo's beats on the local stack: the bridge agent hires inference from
// its owner's grant (hold, answer, capture, receipt), a payee from a prompt
// injection is refused on chain, and an over-threshold payment waits for the
// owner's approval, then goes through with the same payment id.
func TestDemoAgentPays(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 4*time.Minute)
	owner := master(t, ctx, e)
	seller, mallory := freshKey(t).Key().String(), freshKey(t).Key().String()
	d := startDemo(t, e, owner, seller, mallory, fakeLLM(t).URL, false)

	if code, body := postJSON(t, d.url, "/api/demo/pay", `{"grant":"1","payee":"`+seller+`","amount":"1"}`); code != 403 || !strings.Contains(body, "owner_not_allowed") {
		t.Fatalf("another owner's grant: %d %s", code, body)
	}
	other, _, err := e.c.CallWith(ctx, owner, chain.TxOpts{Send: "1000000ugnot"}, behalf, "OpenGrant",
		freshKey(t).Key().String(), "session", "budget=1000000;payees="+seller, owner.Caller().String(),
		strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
	if err != nil {
		t.Fatal(err)
	}
	if code, body := postJSON(t, d.url, "/api/demo/pay", `{"grant":"`+other+`","payee":"`+seller+`","amount":"1"}`); code != 403 || !strings.Contains(body, "wrong_grant") {
		t.Fatalf("a grant to another key: %d %s", code, body)
	}
	gid, _, err := e.c.CallWith(ctx, owner, chain.TxOpts{Send: "5000000ugnot"}, behalf, "OpenGrant",
		d.agent, "session", "budget=5000000;max=3000000;approve_above=2000000;payees="+inference+","+seller, owner.Caller().String(),
		strconv.FormatInt(time.Now().Add(23*time.Hour).Unix(), 10))
	if err != nil {
		t.Fatal(err)
	}

	code, body := postJSON(t, d.url, "/api/demo/hire", `{"grant":"`+gid+`","prompt":"summarize my week"}`)
	var h demoagent.Hired
	if code != 200 || json.Unmarshal([]byte(body), &h) != nil || h.Output != "answer: summarize my week" || h.Receipt == nil || h.CaptureTx == "" {
		t.Fatalf("hire %d %s", code, body)
	}
	if h.Hold != gid+"/"+h.Task || h.Price != "100000" {
		t.Fatalf("hire %+v", h)
	}
	if s := holdState(t, ctx, e, h.Hold); s != "captured" {
		t.Fatalf("hold %s", s)
	}
	if s := taskState(t, ctx, e, h.Task); s != "TASK_STATE_COMPLETED" {
		t.Fatalf("task %s", s)
	}
	root, pid, _ := strings.Cut(h.Hold, "/")
	resp, err := http.Get(d.url + "/api/holds/" + root + "/" + pid + "/receipt")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("receipt %v %v", resp.StatusCode, err)
	}
	resp.Body.Close()

	pay := func(payee, amount, pid string) demoagent.Paid {
		t.Helper()
		body := `{"grant":"` + gid + `","payee":"` + payee + `","amount":"` + amount + `"`
		if pid != "" {
			body += `,"paymentId":"` + pid + `"`
		}
		code, out := postJSON(t, d.url, "/api/demo/pay", body+"}")
		var p demoagent.Paid
		if code != 200 || json.Unmarshal([]byte(out), &p) != nil {
			t.Fatalf("pay %d %s", code, out)
		}
		return p
	}
	if p := pay(mallory, "1000000", ""); p.Result != "payee_not_allowed" {
		t.Fatalf("injected payee: %+v", p)
	}
	p := pay(seller, "2500000", "")
	task, ok := strings.CutPrefix(p.Result, "needs_approval:")
	if !ok {
		t.Fatalf("over threshold: %+v", p)
	}
	if r, _, err := e.c.Call(ctx, owner, behalf, "Approve", task); err != nil {
		t.Fatalf("Approve %q %v", r, err)
	}
	if p2 := pay(seller, "2500000", p.PaymentID); p2.Result != "ok:"+gid+"/"+p.PaymentID {
		t.Fatalf("retry after approval: %+v", p2)
	}

	// The directory reads the realm's price and its r/agents record.
	resp, err = http.Get(d.url + "/api/agents")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var dir struct {
		Agents []struct {
			Price  *int64
			Skills []struct{ ID string }
			Stats  struct{ Earned int }
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&dir); err != nil || len(dir.Agents) != 1 {
		t.Fatalf("agents %v %+v", err, dir)
	}
	if a := dir.Agents[0]; a.Price == nil || *a.Price != 100000 || len(a.Skills) == 0 || a.Stats.Earned < 1 {
		t.Fatalf("inference in the directory: %+v", a)
	}
}

// With open binding a second owner binds the agent beside the first and
// has it hire from their own grant with their own key; both keys work.
func TestDemoAgentTwoOwners(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 4*time.Minute)
	alice, bob := master(t, ctx, e), master(t, ctx, e)
	seller, mallory := freshKey(t).Key().String(), freshKey(t).Key().String()
	d := startDemo(t, e, alice, seller, mallory, fakeLLM(t).URL, true)
	bobKey := bindDemo(t, e, d.url, bob)
	if bobKey == d.agent {
		t.Fatal("one key for two owners")
	}
	hire := func(o chain.Signer, key string) {
		t.Helper()
		gid, _, err := e.c.CallWith(ctx, o, chain.TxOpts{Send: "1000000ugnot"}, behalf, "OpenGrant",
			key, "session", "budget=1000000;payees="+inference, o.Caller().String(), strconv.FormatInt(time.Now().Add(23*time.Hour).Unix(), 10))
		if err != nil {
			t.Fatal(err)
		}
		code, body := postJSON(t, d.url, "/api/demo/hire", `{"grant":"`+gid+`","prompt":"hi"}`)
		var h demoagent.Hired
		if code != 200 || json.Unmarshal([]byte(body), &h) != nil || h.CaptureTx == "" {
			t.Fatalf("hire on %s's grant: %d %s", o.Caller(), code, body)
		}
		if s := taskState(t, ctx, e, h.Task); s != "TASK_STATE_COMPLETED" {
			t.Fatalf("task %s", s)
		}
	}
	hire(bob, bobKey)
	hire(alice, d.agent)
	resp, err := http.Get(d.url + "/api/demo?owner=" + bob.Caller().String())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	code, body := resp.StatusCode, string(raw)
	if code != 200 || !strings.Contains(body, `"address":"`+bobKey+`"`) || !strings.Contains(body, `"hosted":[{"owner":"`+alice.Caller().String()+`","address":"`+d.agent+`"}]`) {
		t.Fatalf("demo info %d %s", code, body)
	}
}
