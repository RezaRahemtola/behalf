package erc8004

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

const (
	agentsRealm = "gno.land/r/g1x/agents/v0"
	echoRealm   = "gno.land/r/g1x/agents/echo/v0"
	registry    = "eip155:84532:0x8004A818BFB912233c491871b3d84c89A494BD9e"
)

type fakeChain struct {
	out   map[string]string
	calls *int
}

func (f fakeChain) Render(_ context.Context, pkg, path string) (string, error) {
	if f.calls != nil {
		*f.calls++
	}
	if pkg != agentsRealm {
		return "", errors.New("wrong realm")
	}
	if s, ok := f.out[path]; ok {
		return s, nil
	}
	return "agent not found", nil
}

func chainWithEcho() fakeChain {
	return fakeChain{out: map[string]string{
		echoRealm + "/registration.json": `{"type":"https://eips.ethereum.org/EIPS/eip-8004#registration-v1","name":"echo","description":"Behalf agent ` + echoRealm + ` built from github.com/x/behalf@abc","services":[{"name":"a2a","endpoint":"` + echoRealm + `"}],"x402Support":true,"active":true,"registrations":[]}`,
	}}
}

func serve(t *testing.T, agents []Agent) *httptest.Server {
	t.Helper()
	s, err := New(Config{Chain: chainWithEcho(), AgentsRealm: agentsRealm, BaseURL: "https://b.example", ChainID: "onyx-1", Registry: registry, Agents: agents})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, url string, out any) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil && resp.StatusCode == 200 {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}

func TestAgentFile(t *testing.T) {
	srv := serve(t, []Agent{{Name: "echo", Realm: echoRealm, AgentID: 11038, X402: true}})
	var f File
	if c := get(t, srv.URL+"/agents/echo/registration.json", &f); c != 200 {
		t.Fatalf("status %d", c)
	}
	if f.Name != "echo" || !f.X402Support || !f.Active {
		t.Fatalf("file %+v", f)
	}
	want := []Service{
		{Name: "a2a", Endpoint: echoRealm},
		{Name: "A2A", Endpoint: "https://b.example/agents/echo/.well-known/agent-card.json", Version: "1.0.1"},
		{Name: "gno", Endpoint: "gno:onyx-1:" + RealmAddress(echoRealm)},
	}
	if len(f.Services) != len(want) {
		t.Fatalf("services %+v", f.Services)
	}
	for i := range want {
		if f.Services[i] != want[i] {
			t.Errorf("service %d: %+v, want %+v", i, f.Services[i], want[i])
		}
	}
	if len(f.Registrations) != 1 || f.Registrations[0] != (Registration{11038, registry}) {
		t.Fatalf("registrations %+v", f.Registrations)
	}
}

// The realm render says x402Support true for every agent; only paid agents
// keep it.
func TestPaidAgentListsMPP(t *testing.T) {
	srv := serve(t, []Agent{{Name: "echo", Realm: echoRealm, X402: true, MPP: "https://b.example/mpp/echo"}})
	var f File
	get(t, srv.URL+"/agents/echo/registration.json", &f)
	last := f.Services[len(f.Services)-1]
	if last != (Service{Name: "MPP", Endpoint: "https://b.example/mpp/echo", Version: MPPVersion}) || !f.X402Support {
		t.Fatalf("services %+v x402 %v", f.Services, f.X402Support)
	}
}

func TestX402SupportFollowsConfig(t *testing.T) {
	srv := serve(t, []Agent{{Name: "echo", Realm: echoRealm}})
	var f File
	if c := get(t, srv.URL+"/agents/echo/registration.json", &f); c != 200 || f.X402Support {
		t.Fatalf("unpaid agent: %d %+v", c, f)
	}
}

func TestUnregisteredHasEmptyRegistrations(t *testing.T) {
	srv := serve(t, []Agent{{Name: "echo", Realm: echoRealm}})
	var raw map[string]json.RawMessage
	get(t, srv.URL+"/agents/echo/registration.json", &raw)
	if string(raw["registrations"]) != "[]" {
		t.Fatalf("registrations %s", raw["registrations"])
	}
}

func TestUnknownAndUnrenderable(t *testing.T) {
	srv := serve(t, []Agent{{Name: "echo", Realm: echoRealm}, {Name: "gone", Realm: "gno.land/r/g1x/agents/gone/v0"}})
	if c := get(t, srv.URL+"/agents/nope/registration.json", nil); c != 404 {
		t.Errorf("unknown: %d", c)
	}
	if c := get(t, srv.URL+"/agents/gone/registration.json", nil); c != 502 {
		t.Errorf("unregistered in r/agents: %d", c)
	}
}

func TestListing(t *testing.T) {
	srv := serve(t, []Agent{{Name: "echo", Realm: echoRealm, AgentID: 7}, {Name: "names", Realm: "x"}})
	var l struct{ Registrations []Registration }
	get(t, srv.URL+"/.well-known/agent-registration.json", &l)
	if len(l.Registrations) != 1 || l.Registrations[0].AgentID != 7 {
		t.Fatalf("listing %+v", l)
	}
}

func TestNewRejectsBadRegistry(t *testing.T) {
	_, err := New(Config{Chain: chainWithEcho(), AgentsRealm: agentsRealm, BaseURL: "https://b", ChainID: "c", Registry: "0x8004"})
	if err == nil {
		t.Fatal("want error")
	}
}

func TestFileCachedPerAgent(t *testing.T) {
	calls := 0
	fc := chainWithEcho()
	fc.calls = &calls
	s, err := New(Config{Chain: fc, AgentsRealm: agentsRealm, BaseURL: "https://b.example", ChainID: "c", Registry: registry,
		Agents: []Agent{{Name: "echo", Realm: echoRealm}}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	mux := http.NewServeMux()
	s.Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for i := 0; i < 3; i++ {
		get(t, srv.URL+"/agents/echo/registration.json", nil)
	}
	if calls != 1 {
		t.Fatalf("%d renders for 3 GETs", calls)
	}
	now = now.Add(CacheTTL + time.Second)
	get(t, srv.URL+"/agents/echo/registration.json", nil)
	if calls != 2 {
		t.Fatalf("%d renders after expiry", calls)
	}
}

func TestFileEqualsRenderOutsideBridgeFields(t *testing.T) {
	srv := serve(t, []Agent{{Name: "echo", Realm: echoRealm, AgentID: 1}})
	var served map[string]any
	get(t, srv.URL+"/agents/echo/registration.json", &served)
	var rendered map[string]any
	if err := json.Unmarshal([]byte(chainWithEcho().out[echoRealm+"/registration.json"]), &rendered); err != nil {
		t.Fatal(err)
	}
	for _, m := range []map[string]any{served, rendered} {
		delete(m, "services")
		delete(m, "registrations")
		delete(m, "x402Support")
	}
	if !reflect.DeepEqual(served, rendered) {
		t.Fatalf("served %v, render %v", served, rendered)
	}
}
