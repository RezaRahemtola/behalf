//go:build e2e

package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"behalf/bridge/internal/erc8004"
)

// The bridge-served registration file is r/agents' render plus the bridge's
// own services and the configured registrations.
func TestERC8004FileMatchesRealmRender(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 30*time.Second)
	agentsRealm := "gno.land/r/" + ns + "/agents/v0"
	const registry = "eip155:84532:0x8004A818BFB912233c491871b3d84c89A494BD9e"
	srv, err := erc8004.New(erc8004.Config{
		Chain: e.c, AgentsRealm: agentsRealm, BaseURL: "https://bridge.example", ChainID: "dev", Registry: registry,
		Agents: []erc8004.Agent{{Name: "echo", Realm: echo, AgentID: 4242}, {Name: "names", Realm: "gno.land/r/" + ns + "/agents/names/v0"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	srv.Register(mux)
	hs := httptest.NewServer(mux)
	defer hs.Close()

	for _, name := range []string{"echo", "names"} {
		realm := map[string]string{"echo": echo, "names": "gno.land/r/" + ns + "/agents/names/v0"}[name]
		raw, err := e.c.Render(ctx, agentsRealm, realm+"/registration.json")
		if err != nil {
			t.Fatal(err)
		}
		var chainFile, served erc8004.File
		if err := json.Unmarshal([]byte(raw), &chainFile); err != nil {
			t.Fatalf("%s: r/agents render %q: %v", name, raw, err)
		}
		resp, err := http.Get(hs.URL + "/agents/" + name + "/registration.json")
		if err != nil {
			t.Fatal(err)
		}
		servedRaw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s: served %d: %v", name, resp.StatusCode, err)
		}
		if err := json.Unmarshal(servedRaw, &served); err != nil {
			t.Fatal(err)
		}

		if a, b := withoutBridgeFields(t, []byte(raw)), withoutBridgeFields(t, servedRaw); !reflect.DeepEqual(a, b) {
			t.Errorf("%s: served %v differs from render %v", name, b, a)
		}
		if served.X402Support {
			t.Errorf("%s: unpaid agent claims x402Support", name)
		}
		if len(served.Services) != len(chainFile.Services)+2 {
			t.Fatalf("%s: services %+v vs render %+v", name, served.Services, chainFile.Services)
		}
		for i, s := range chainFile.Services {
			if served.Services[i] != s {
				t.Errorf("%s: service %d: %+v, want %+v", name, i, served.Services[i], s)
			}
		}
		extra := served.Services[len(chainFile.Services):]
		if extra[0].Name != "A2A" || extra[0].Endpoint != erc8004.CardURL("https://bridge.example", name) {
			t.Errorf("%s: A2A service %+v", name, extra[0])
		}
		if extra[1].Endpoint != "gno:dev:"+erc8004.RealmAddress(realm) {
			t.Errorf("%s: gno service %+v", name, extra[1])
		}
		wantRegs := 0
		if name == "echo" {
			wantRegs = 1
		}
		if len(served.Registrations) != wantRegs ||
			(wantRegs == 1 && served.Registrations[0] != (erc8004.Registration{AgentID: 4242, AgentRegistry: registry})) {
			t.Errorf("%s: registrations %+v", name, served.Registrations)
		}
	}
}

// withoutBridgeFields decodes a registration file without the fields the
// bridge adds or overrides.
func withoutBridgeFields(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "services")
	delete(m, "registrations")
	delete(m, "x402Support")
	return m
}
