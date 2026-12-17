package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"

	"behalf/bridge/internal/demoagent"
	"behalf/bridge/internal/events"
	"behalf/bridge/internal/infer"
	"behalf/bridge/internal/session"
)

const (
	agentsRealm = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0"
	inferRealm  = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0"
	namesRealm  = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/names/v0"
)

type fakeDemo struct {
	mu    sync.Mutex
	hires []string
	pays  []string
	err   error
}

// Info holds agentKey from owner only.
func (d *fakeDemo) Info(o string) demoagent.Info {
	i := demoagent.Info{Client: "app-agent", Payee: other, Inference: inferRealm, PerHour: 30}
	if o == owner {
		i.Address = agentKey
	}
	return i
}

func (d *fakeDemo) Hire(_ context.Context, grant, prompt string) (*demoagent.Hired, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hires = append(d.hires, grant+" "+prompt)
	h := &demoagent.Hired{Task: "t1", Price: "100000", Hold: grant + "/t1", Output: "answer", Receipt: &infer.Receipt{Task: "t1"}}
	return h, d.err
}

func (d *fakeDemo) Pay(_ context.Context, grant, payee string, amount int64, pid string) (*demoagent.Paid, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pays = append(d.pays, grant+" "+payee+" "+itoa(int(amount))+" "+pid)
	return &demoagent.Paid{PaymentID: pid, Result: "payee_not_allowed"}, d.err
}

// payers lists one bound and one unbound bridge agent.
type payers struct{}

func (payers) Agents(string) []session.AgentInfo {
	return []session.AgentInfo{{Name: "app-agent", Label: "Demo agent", Bound: true, Address: agentKey, Master: owner}, {Name: "spare", Label: "Spare"}}
}

func (payers) Prepare(context.Context, string, crypto.Address, int64, time.Duration, string, string) (*session.Prepared, error) {
	return nil, errors.New("unused")
}

func (payers) Commit(context.Context, string, crypto.Address) (session.AgentInfo, error) {
	return session.AgentInfo{}, errors.New("unused")
}

type agentsFixture struct {
	c    *fakeChain
	h    http.Handler
	demo *fakeDemo
}

func newAgents(t *testing.T, demo bool) *agentsFixture {
	t.Helper()
	return newAgentsWith(t, demo, nil, payers{})
}

func newAgentsWith(t *testing.T, demo bool, feed Subscriber, ba BridgeAgents) *agentsFixture {
	t.Helper()
	c := &fakeChain{
		height: 100,
		evals:  map[string]string{inferRealm + ".price": "100000"},
		stats: map[string]string{
			agentKey:   `{"id":"` + agentKey + `","actions":3,"denied":1,"deniedByReason":{"payee_not_allowed":1}}`,
			inferRealm: `{"id":"` + inferRealm + `","actions":0,"volume":0,"captured":0,"denied":0,"deniedByReason":{},"distinctCounterparties":0,"earned":3,"earnedVolume":300000}`,
		},
	}
	f := &agentsFixture{c: c, demo: &fakeDemo{}}
	cfg := Config{
		BaseURL: "https://bridge.example", Escrow: escrow, Gnoweb: "https://gnoweb.example", AgentsRealm: agentsRealm,
		App: &App{RPCPublic: "http://127.0.0.1:26657", Lookback: 1000}, RateLimit: RateLimit{PerSecond: 1000, Burst: 1000},
		Agents: []RealmAgent{
			{Name: "names", Realm: namesRealm},
			{Name: "inference", Realm: inferRealm, Paid: true, PayURL: "https://bridge.example/pay/inference", MPPURL: "https://bridge.example/mpp/inference", Registration: true},
		},
		Cards: func(name string) any {
			if name != "inference" {
				return nil
			}
			return map[string]any{"name": "Inference", "description": "Paid AI inference.", "version": "1.0.0",
				"skills": []map[string]any{{"id": "infer", "name": "Infer", "description": "Answers a prompt", "tags": []string{"ai"}}}}
		},
		BridgeAgents: ba,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if demo {
		cfg.Demo = f.demo
	}
	s, err := New(c, feed, cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.h = s.Handler()
	return f
}

// perOwner is a per-owner bridge agent holding two keys, neither bound for
// the empty owner.
type perOwner struct{ payers }

const key2 = "g1u7y667z64x2h7vc6fmpcprgey4ck233jaww9zq"

func (perOwner) Agents(string) []session.AgentInfo {
	return []session.AgentInfo{{Name: "app-agent", Label: "Demo agent", PerOwner: true, Keys: []string{agentKey, key2}}}
}

func taskEvent(realm, task, state string, h int64) events.Event {
	return events.Event{Type: "TaskUpdated", PkgPath: realm, Height: h, Attrs: map[string]string{"task": task, "state": state}}
}

// Each realm agent counts its tasks by latest state from TaskUpdated
// history, scanning only new blocks on later refreshes; a per-owner agent
// sums its keys' stats.
func TestAPIAgentsTasks(t *testing.T) {
	feed := &fakeFeed{indexed: 100, history: []events.Event{
		taskEvent(inferRealm, "a", "TASK_STATE_SUBMITTED", 10),
		taskEvent(inferRealm, "a", "TASK_STATE_INPUT_REQUIRED", 10),
		taskEvent(inferRealm, "a", "TASK_STATE_COMPLETED", 12),
		taskEvent(inferRealm, "b", "TASK_STATE_SUBMITTED", 20),
		taskEvent(inferRealm, "b", "TASK_STATE_FAILED", 21),
		taskEvent(inferRealm, "c", "TASK_STATE_SUBMITTED", 30),
		taskEvent(inferRealm, "c", "TASK_STATE_INPUT_REQUIRED", 30),
		taskEvent(namesRealm, "n", "TASK_STATE_SUBMITTED", 40),
		taskEvent(namesRealm, "n", "TASK_STATE_COMPLETED", 40),
		{Type: "Other", PkgPath: namesRealm, Height: 41, Attrs: map[string]string{"task": "x", "state": "TASK_STATE_COMPLETED"}},
	}}
	f := newAgentsWith(t, false, feed, perOwner{})
	f.c.stats[key2] = `{"id":"` + key2 + `","registered":true,"actions":2,"volume":500,"denied":2,"deniedByReason":{"payee_not_allowed":1,"over_budget":1}}`
	type out struct {
		Agents       []agentOut
		BridgeAgents []payerOut
	}
	_, body, _ := get(t, f.h, "/api/agents")
	got := decode[out](t, body)
	n, inf := got.Agents[0].Tasks, got.Agents[1].Tasks
	if n == nil || *n != (taskCounts{Total: 1, Completed: 1}) {
		t.Fatalf("names %+v", n)
	}
	if inf == nil || *inf != (taskCounts{Total: 3, Completed: 1, Failed: 1, Open: 1}) {
		t.Fatalf("inference %+v", inf)
	}
	var st struct {
		Actions, Volume, Denied, Keys int
		Registered                    bool
		DeniedByReason                map[string]int
	}
	if len(got.BridgeAgents) != 1 || json.Unmarshal(got.BridgeAgents[0].Stats, &st) != nil || st.Actions != 5 || st.Volume != 500 || st.Denied != 3 ||
		st.Keys != 2 || !st.Registered || st.DeniedByReason["payee_not_allowed"] != 2 || st.DeniedByReason["over_budget"] != 1 {
		t.Fatalf("per-owner stats %s", got.BridgeAgents[0].Stats)
	}

	feed.mu.Lock()
	feed.history = append(feed.history, taskEvent(inferRealm, "c", "TASK_STATE_COMPLETED", 105))
	feed.indexed, f.c.height = 110, 110
	ranges := len(feed.ranges)
	feed.mu.Unlock()
	time.Sleep(listTTL + 100*time.Millisecond)
	_, body, _ = get(t, f.h, "/api/agents")
	got = decode[out](t, body)
	if inf := got.Agents[1].Tasks; inf == nil || *inf != (taskCounts{Total: 3, Completed: 2, Failed: 1}) {
		t.Fatalf("after refresh %+v", inf)
	}
	feed.mu.Lock()
	defer feed.mu.Unlock()
	for _, r := range feed.ranges[ranges:] {
		if r != [2]int64{101, 110} {
			t.Fatalf("rescanned %v", feed.ranges[ranges:])
		}
	}
}

// The directory lists each realm agent with its card, price, payment URLs
// and track record; reads are cached.
func TestAPIAgents(t *testing.T) {
	f := newAgents(t, false)
	code, body, _ := get(t, f.h, "/api/agents")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	got := decode[struct {
		Agents       []agentOut
		BridgeAgents []payerOut
	}](t, body)
	if len(got.Agents) != 2 {
		t.Fatalf("%s", body)
	}
	n, inf := got.Agents[0], got.Agents[1]
	if n.Name != "names" || n.Price != nil || (n.Stats != nil && string(n.Stats) != "null") || len(n.Skills) != 0 || n.Registration != "" ||
		n.Card != "/agents/names/.well-known/agent-card.json" || n.Gnoweb != "https://gnoweb.example/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/names/v0" {
		t.Fatalf("names %+v", n)
	}
	if inf.Title != "Inference" || inf.Description != "Paid AI inference." || inf.Price == nil || *inf.Price != 100000 ||
		len(inf.Skills) != 1 || inf.Skills[0].ID != "infer" || inf.PayURL == "" || inf.MPPURL == "" ||
		inf.Registration != "/agents/inference/registration.json" ||
		inf.Profile != "https://gnoweb.example/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0:"+inferRealm {
		t.Fatalf("inference %+v", inf)
	}
	var st struct{ Earned, EarnedVolume int }
	if json.Unmarshal(inf.Stats, &st) != nil || st.Earned != 3 || st.EarnedVolume != 300000 {
		t.Fatalf("stats %s", inf.Stats)
	}
	if len(got.BridgeAgents) != 2 || got.BridgeAgents[0].Address != agentKey || !strings.Contains(string(got.BridgeAgents[0].Stats), "payee_not_allowed") ||
		got.BridgeAgents[0].Profile != "https://gnoweb.example/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0:"+agentKey ||
		got.BridgeAgents[1].Address != "" || string(got.BridgeAgents[1].Stats) != "null" {
		t.Fatalf("bridge agents %+v", got.BridgeAgents)
	}
	calls := f.c.calls
	get(t, f.h, "/api/agents")
	if f.c.calls != calls {
		t.Fatalf("not cached: %d reads", f.c.calls-calls)
	}
	if code, _, _ := get(t, f.h, "/api/demo"); code != 404 {
		t.Fatalf("demo off: /api/demo %d", code)
	}
	if code := postJSON(t, f.h, "/api/demo/hire", "https://bridge.example", `{"grant":"3","prompt":"x"}`); code != 404 && code != 405 {
		t.Fatalf("demo off: hire %d", code)
	}
}

func demoPost(t *testing.T, h http.Handler, path, origin, body, ip string) (int, string) {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	req.RemoteAddr = ip + ":1234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// The demo endpoints exist only with the demo on; POSTs are same-origin,
// strict and rate limited, and chain failures never echo node errors.
func TestAPIDemo(t *testing.T) {
	f := newAgents(t, true)
	const origin = "https://bridge.example"
	code, body, _ := get(t, f.h, "/api/demo?owner="+owner)
	if code != 200 || !strings.Contains(body, `"address":"`+agentKey+`"`) {
		t.Fatalf("info %d %s", code, body)
	}
	if code, body, _ := get(t, f.h, "/api/demo"); code != 200 || strings.Contains(body, `"address"`) {
		t.Fatalf("info without owner %d %s", code, body)
	}
	if code, _, _ := get(t, f.h, "/api/demo?owner=nope"); code != 400 {
		t.Fatalf("bad owner %d", code)
	}
	if _, body, _ := get(t, f.h, "/api/config?owner="+owner); !strings.Contains(body, `"demo":{"client":"app-agent","address":"`+agentKey+`"`) {
		t.Fatalf("config %s", body)
	}
	code, body = demoPost(t, f.h, "/api/demo/hire", origin, `{"grant":"3","prompt":"hi"}`, "10.0.0.1")
	if code != 200 || !strings.Contains(body, `"hold":"3/t1"`) || f.demo.hires[0] != "3 hi" {
		t.Fatalf("hire %d %s", code, body)
	}
	code, body = demoPost(t, f.h, "/api/demo/pay", origin, `{"grant":"3","payee":"`+other+`","amount":"2500000","paymentId":"ds-1"}`, "10.0.0.1")
	if code != 200 || !strings.Contains(body, `"result":"payee_not_allowed"`) || f.demo.pays[0] != "3 "+other+" 2500000 ds-1" {
		t.Fatalf("pay %d %s", code, body)
	}
	for _, c := range []struct{ path, origin, body string }{
		{"/api/demo/hire", "https://evil.example", `{"grant":"3","prompt":"hi"}`},
		{"/api/demo/hire", origin, `{"grant":"3","prompt":"hi","extra":1}`},
		{"/api/demo/pay", origin, `{"grant":"3","payee":"x","amount":"1.5"}`},
		{"/api/demo/pay", origin, `{"grant":"3","payee":"x","amount":"007"}`},
	} {
		if code, body := demoPost(t, f.h, c.path, c.origin, c.body, "10.0.0.2"); code != 400 && code != 403 {
			t.Errorf("%+v: %d %s", c, code, body)
		}
	}
	f.demo.err = &demoagent.Error{Status: 502, Code: "chain", Msg: "Authorize: node said secret-internal-thing"}
	code, body = demoPost(t, f.h, "/api/demo/hire", origin, `{"grant":"3","prompt":"hi"}`, "10.0.0.3")
	if code != 502 || strings.Contains(body, "secret-internal") || !strings.Contains(body, `"code":"chain"`) || !strings.Contains(body, `"hire":`) {
		t.Fatalf("failure %d %s", code, body)
	}
	f.demo.err = &demoagent.Error{Status: 403, Code: "wrong_grant", Msg: "grant 4 is not for the demo agent's key"}
	if code, body := demoPost(t, f.h, "/api/demo/pay", origin, `{"grant":"4","payee":"`+other+`","amount":"1"}`, "10.0.0.3"); code != 403 || !strings.Contains(body, "not for the demo agent") {
		t.Fatalf("refusal %d %s", code, body)
	}
	// The per-IP demo bucket holds 6 actions.
	n := 0
	for i := 0; i < 10; i++ {
		if code, _ := demoPost(t, f.h, "/api/demo/pay", origin, `{"grant":"3","payee":"`+other+`","amount":"1"}`, "10.0.0.4"); code == 429 {
			n++
		}
	}
	if n != 4 {
		t.Fatalf("%d of 10 rate limited, want 4", n)
	}
}

// A price the realm does not answer is null, not an error.
func TestAPIAgentsPriceUnreadable(t *testing.T) {
	f := newAgents(t, false)
	f.c.evals = nil
	code, body, _ := get(t, f.h, "/api/agents")
	got := decode[struct{ Agents []agentOut }](t, body)
	if code != 200 || len(got.Agents) != 2 || got.Agents[1].Price != nil || got.Agents[1].Stats == nil {
		t.Fatalf("%d %s", code, body)
	}
}
