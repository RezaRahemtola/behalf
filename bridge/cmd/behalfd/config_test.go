package main

import (
	"behalf/bridge/internal/web"
	"crypto/ed25519"
	"encoding/base64"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"behalf/bridge/internal/infer"
	"behalf/bridge/internal/session"
)

func TestRateLimitBurstDefault(t *testing.T) {
	for _, tc := range []struct {
		rl        string
		ps        float64
		burst     int
		wantError bool
	}{
		{`{}`, 5, 20, false},
		{`{"perSecond": 0.5}`, 0.5, 1, false},
		{`{"perSecond": 3.2}`, 3.2, 4, false},
		{`{"perSecond": 2, "burst": 7}`, 2, 7, false},
		{`{"perSecond": -1}`, 0, 0, true},
	} {
		p := filepath.Join(t.TempDir(), "c.json")
		os.WriteFile(p, []byte(`{"listen":"l","rpc":"r","chainId":"dev","agents":[{"name":"a","realm":"gno.land/r/x/a"}],"signers":{"k":{"mnemonicFile":"m"}},"clients":[{"name":"c","signer":"k","tokenEnv":"T"}],"rateLimit":`+tc.rl+`}`), 0o600)
		c, err := loadConfig(p)
		if tc.wantError {
			if err == nil {
				t.Errorf("%s accepted", tc.rl)
			}
			continue
		}
		if err != nil || c.RateLimit.PerSecond != tc.ps || c.RateLimit.Burst != tc.burst {
			t.Errorf("%s: %+v %v", tc.rl, c, err)
		}
	}
}

func TestWebConfigWithKeygen(t *testing.T) {
	dir := t.TempDir()
	var out, errb strings.Builder
	if code := vapidKeygen([]string{"-out", filepath.Join(dir, "vapid.json")}, &out, &errb); code != 0 {
		t.Fatalf("keygen %d: %s", code, errb.String())
	}
	if fi, _ := os.Stat(filepath.Join(dir, "vapid.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if code := vapidKeygen([]string{"-out", filepath.Join(dir, "vapid.json")}, &out, &errb); code == 0 {
		t.Fatal("keygen overwrote an existing file")
	}
	p := filepath.Join(dir, "c.json")
	os.WriteFile(p, []byte(`{"listen":"127.0.0.1:1","rpc":"r","chainId":"dev","escrow":"gno.land/r/x/behalf/v0","agents":[{"name":"a","realm":"gno.land/r/x/a"}],"signers":{"k":{"mnemonicFile":"m"}},"clients":[{"name":"c","signer":"k","tokenEnv":"T"}],
		"web":{"gnoweb":"http://127.0.0.1:8888","gnotif":{"server":"https://gnotif.xyz/onyx"},"push":{"vapidFile":"vapid.json","subject":"mailto:a@b.c","storeFile":"push.json"}}}`), 0o600)
	c, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	wc, err := c.webConfig()
	if err != nil || wc.Push == nil || wc.Push.StoreFile != filepath.Join(dir, "push.json") ||
		!strings.Contains(out.String(), wc.Push.VAPID.PublicKey()) || wc.BaseURL != "http://127.0.0.1:1" {
		t.Fatalf("%+v %v", wc, err)
	}
}

const ns = "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigValidation(t *testing.T) {
	base := func(extra string) string {
		return `{"listen":"127.0.0.1:1","rpc":"r","chainId":"dev",` + extra + `}`
	}
	ok := `"signers":{"k":{"mnemonicFile":"m"}},"clients":[{"name":"c","signer":"k","tokenEnv":"T"}]`
	agents := `"agents":[{"name":"names","realm":"gno.land/r/{ns}/agents/names/v0"},{"name":"approvals","realm":"gno.land/r/{ns}/behalf/v0","kind":"approvals"}]`
	for _, tc := range []struct {
		name, body, err string
	}{
		{"ns substitution", base(`"namespace":"` + ns + `","escrow":"gno.land/r/{ns}/behalf/v0",` + ok + `,` + agents), ""},
		{"ns from escrow", base(`"escrow":"gno.land/r/` + ns + `/behalf/v0",` + ok + `,"agents":[{"name":"a","realm":"gno.land/r/` + ns + `/a"}]`), ""},
		{"placeholder without ns", base(ok + `,` + agents), "uses {ns} but namespace is not set"},
		{"bad ns", base(`"namespace":"alice",` + ok + `,` + agents), "namespace \"alice\""},
		{"missing required", `{"listen":"l"}`, "are required"},
		{"unknown field", base(`"bogus":1,` + ok + `,` + agents), "unknown field"},
		{"unknown client signer", base(`"namespace":"` + ns + `","clients":[{"name":"c","signer":"nope","tokenEnv":"T"}],` + agents), `signer "nope" not configured`},
		{"two token sources", base(`"namespace":"` + ns + `","signers":{"k":{"mnemonicFile":"m"}},"clients":[{"name":"c","signer":"k","tokenEnv":"T","tokenSHA256":"ab"}],` + agents), "exactly one of tokenSHA256"},
		{"duplicate client", base(`"namespace":"` + ns + `","signers":{"k":{"mnemonicFile":"m"}},"clients":[{"name":"c","signer":"k","tokenEnv":"T"},{"name":"c","signer":"k","tokenEnv":"U"}],` + agents), "duplicate"},
		{"two key sources", base(`"namespace":"` + ns + `","signers":{"k":{"mnemonicFile":"m","sessionFile":"s"}},"clients":[{"name":"c","signer":"k","tokenEnv":"T"}],` + agents), "exactly one of sessionFile"},
		{"session file with master", base(`"namespace":"` + ns + `","signers":{"k":{"sessionFile":"s","master":"` + ns + `"}},"clients":[{"name":"c","signer":"k","tokenEnv":"T"}],` + agents), "drop master"},
		{"bad kind", base(ok + `,"agents":[{"name":"a","realm":"gno.land/r/x/a","kind":"robot"}]`), "kind \"robot\""},
		{"non-realm path", base(ok + `,"agents":[{"name":"a","realm":"gno.land/p/x/a"}]`), "not a gno.land/r/ path"},
		{"duplicate agent", base(ok + `,"agents":[{"name":"a","realm":"gno.land/r/x/a"},{"name":"a","realm":"gno.land/r/x/b"}]`), "duplicate"},
		{"paid without escrow", base(ok + `,"agents":[{"name":"a","realm":"gno.land/r/x/a","paid":true}]`), "set escrow"},
		{"unknown default", base(ok + `,"default":"zz","agents":[{"name":"a","realm":"gno.land/r/x/a"}]`), "default agent"},
		{"web without escrow", base(ok + `,"web":{},"agents":[{"name":"a","realm":"gno.land/r/x/a"}]`), "web needs escrow"},
		{"push incomplete", base(`"escrow":"gno.land/r/x/behalf/v0",` + ok + `,"web":{"push":{"vapidFile":"v"}},"agents":[{"name":"a","realm":"gno.land/r/x/a"}]`), "web.push needs"},
		{"unknown sessions master", base(ok + `,"sessions":{"master":"owner"},"agents":[{"name":"a","realm":"gno.land/r/x/a"}]`), "sessions.master"},
		{"negative cache", base(ok + `,"cache":{"maxTasks":-1},"agents":[{"name":"a","realm":"gno.land/r/x/a"}]`), "must not be negative"},
		{"reclaim interval without signer", base(`"escrow":"gno.land/r/x/behalf/v0",` + ok + `,"reclaim":{"interval":"30m"},"agents":[{"name":"a","realm":"gno.land/r/x/a"}]`), "reclaim.interval"},
		{"reclaim interval too short", base(`"escrow":"gno.land/r/x/behalf/v0",` + ok + `,"reclaim":{"signer":"k","interval":"10s"},"agents":[{"name":"a","realm":"gno.land/r/x/a"}]`), "reclaim.interval"},
		{"reclaim interval", base(`"namespace":"` + ns + `","escrow":"gno.land/r/{ns}/behalf/v0",` + ok + `,"reclaim":{"signer":"k","interval":"30m"},` + agents), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := loadConfig(writeConfig(t, tc.body))
			if tc.err == "" {
				if err != nil {
					t.Fatal(err)
				}
				if c.Namespace != ns || !strings.HasPrefix(c.Agents[0].Realm, "gno.land/r/"+ns+"/") || c.Agents[0].Kind != "realm" ||
					c.Sessions.Dir != "sessions" || c.Reclaim.Max != 20 {
					t.Fatalf("%+v", c)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("got %v, want %q", err, tc.err)
			}
		})
	}
}

// The onyx example's namespace is a placeholder that must not load until
// replaced; the local one loads as is.
func TestExampleConfigs(t *testing.T) {
	onyx, err := os.ReadFile("../../behalfd.example.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := loadConfig(writeConfigIn(t, dir, string(onyx))); err == nil || !strings.Contains(err.Error(), "REPLACE_WITH_DEPLOYER_ADDRESS") {
		t.Fatalf("placeholder namespace accepted: %v", err)
	}
	deployer := "g1nqzz0j37eg09jc66v9wzwnp6m80fn4c6qkdf0y"
	replaced := strings.Replace(string(onyx), "g1REPLACE_WITH_DEPLOYER_ADDRESS", deployer, 1)
	c, err := loadConfig(writeConfigIn(t, dir, replaced))
	if err != nil {
		t.Fatal(err)
	}
	if c.ChainID != "onyx-1" || c.Namespace != deployer || c.Escrow != "gno.land/r/"+deployer+"/behalf/v1" || c.Web == nil || c.payURL("inference") != "https://behalf.example.org/pay/inference" {
		t.Fatalf("onyx: %+v", c)
	}
	c, err = loadConfig("../../behalfd.local.example.json")
	if err != nil {
		t.Fatal(err)
	}
	if c.ChainID != "dev" || c.Namespace != ns || strings.Contains(c.Escrow, "{ns}") || c.Web == nil || c.Inference == nil {
		t.Fatalf("local: %+v", c)
	}
}

func TestWebAppConfig(t *testing.T) {
	c, err := loadConfig("../../behalfd.local.example.json")
	if err != nil {
		t.Fatal(err)
	}
	wc, err := c.webConfig()
	if err != nil || wc.App == nil || wc.App.RPCPublic != "http://127.0.0.1:26657" ||
		wc.ChainID != "dev" || wc.Namespace != ns || wc.AgentsRealm != "gno.land/r/"+ns+"/agents/v0" {
		t.Fatalf("%+v %v", wc, err)
	}
	if len(wc.Agents) != 3 || wc.Agents[2] != (web.RealmAgent{Name: "inference", Realm: "gno.land/r/" + ns + "/agents/inference/v0", Paid: true,
		PayURL: "http://127.0.0.1:8090/pay/inference", MPPURL: "http://127.0.0.1:8090/mpp/inference"}) {
		t.Errorf("realm agents %+v", wc.Agents)
	}
	c.Web.App.RPCPublic = ""
	if wc, err = c.webConfig(); err != nil || wc.App.RPCPublic != c.RPC {
		t.Fatalf("default rpcPublic: %+v %v", wc.App, err)
	}
	c.Web.App.Enabled = false
	if wc, err = c.webConfig(); err != nil || wc.App != nil {
		t.Fatalf("disabled: %+v %v", wc.App, err)
	}
	c.Web.App.Enabled, c.Web.App.MaxStreams = true, -1
	if _, err = c.webConfig(); err == nil {
		t.Fatal("negative maxStreams accepted")
	}
}

func writeConfigIn(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "c.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// Off the dev chain, test1's public-mnemonic namespace is refused, explicit
// or derived from escrow; a non-address escrow namespace never becomes the
// session scope.
func TestNamespaceSafety(t *testing.T) {
	cfg := func(chainID, extra string) string {
		return `{"listen":"l","rpc":"r","chainId":"` + chainID + `",` + extra +
			`"signers":{"k":{"mnemonicFile":"m","master":"` + ns + `"}},"clients":[{"name":"c","signer":"k","tokenEnv":"T"}],"agents":[{"name":"a","realm":"gno.land/r/x/a"}]}`
	}
	for _, tc := range []struct{ chainID, extra, err string }{
		{"onyx-1", `"namespace":"` + ns + `",`, "public"},
		{"onyx-1", `"escrow":"gno.land/r/` + ns + `/behalf/v0",`, "public"},
		{"dev", `"namespace":"` + ns + `",`, ""},
	} {
		_, err := loadConfig(writeConfig(t, cfg(tc.chainID, tc.extra)))
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s %s: %v", tc.chainID, tc.extra, err)
		}
	}
	c, err := loadConfig(writeConfig(t, cfg("onyx-1", `"escrow":"gno.land/r/demo/behalf/v0",`)))
	if err != nil || c.Namespace != "" {
		t.Fatalf("namespace %q from a non-address escrow, %v", c.Namespace, err)
	}
}

func TestPlainKeyClientSignerRefused(t *testing.T) {
	cfg := func(chainID, signer, agent string) string {
		return `{"listen":"l","rpc":"r","chainId":"` + chainID + `","signers":{"k":{` + signer + `}},"clients":[{"name":"c","signer":"k","tokenEnv":"T"}],"agents":[{"name":"a","realm":"gno.land/r/x/a"` + agent + `}]}`
	}
	for _, tc := range []struct {
		chainID, signer, agent string
		err                    bool
	}{
		{"onyx-1", `"mnemonicFile":"m"`, "", true},
		{"onyx-1", `"mnemonicFile":"m","master":"` + ns + `"`, "", false},
		{"onyx-1", `"mnemonicFile":"m"`, `,"tck":true`, false},
		{"dev", `"mnemonicFile":"m"`, "", false},
	} {
		_, err := loadConfig(writeConfig(t, cfg(tc.chainID, tc.signer, tc.agent)))
		if tc.err != (err != nil) || tc.err && !strings.Contains(err.Error(), "plain key") {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestInferenceConfig(t *testing.T) {
	dir := t.TempDir()
	var out, errb strings.Builder
	if code := receiptKeygen([]string{"-out", filepath.Join(dir, "receipt.key")}, &out, &errb); code != 0 {
		t.Fatalf("keygen %d: %s", code, errb.String())
	}
	if code := receiptKeygen([]string{"-out", filepath.Join(dir, "receipt.key")}, &out, &errb); code == 0 {
		t.Fatal("keygen overwrote an existing file")
	}
	os.WriteFile(filepath.Join(dir, "op.mnemonic"), []byte("source bonus chronic canvas draft south burst lottery vacant surface solve popular case indicate oppose farm nothing bullet exhibit title speed wink action roast\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "llm.key"), []byte("sk-test\n"), 0o600)
	cfg := func(inference string) string {
		return `{"listen":"127.0.0.1:1","rpc":"r","chainId":"dev","escrow":"gno.land/r/x/behalf/v0",
			"signers":{"op":{"mnemonicFile":"op.mnemonic"}},"clients":[{"name":"c","signer":"op","tokenEnv":"T"}],
			"agents":[{"name":"inference","realm":"gno.land/r/x/agents/inference/v0","paid":true},{"name":"echo","realm":"gno.land/r/x/echo"}],
			"inference":` + inference + `}`
	}
	good := `{"operator":"op","facilitator":"http://127.0.0.1:8402","receiptKeyFile":"receipt.key","holdWindow":"30m",
		"llm":{"baseURL":"http://llm/v1","model":"m","apiKeyFile":"llm.key"}}`
	p := filepath.Join(dir, "c.json")
	os.WriteFile(p, []byte(cfg(good)), 0o600)
	c, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	ic, err := c.inferConfig()
	if err != nil {
		t.Fatal(err)
	}
	llm := ic.LLM.(*infer.OpenAI)
	if ic.Agent != "inference" || ic.Realm != "gno.land/r/x/agents/inference/v0" || ic.Network != "gno:dev" ||
		llm.APIKey != "sk-test" || ic.HoldWindow != 30*time.Minute || ic.ResultURL != "http://127.0.0.1:1/pay/inference" ||
		!strings.Contains(out.String(), base64.StdEncoding.EncodeToString(ic.ReceiptKey.Public().(ed25519.PublicKey))) {
		t.Fatalf("%+v", ic)
	}
	t.Setenv("T", "a-token-of-16-chars")
	sc, err := c.serverConfig(nil)
	if err != nil || sc.Agents[0].PayURL != "http://127.0.0.1:1/pay/inference" || sc.Agents[1].PayURL != "" ||
		sc.Agents[0].MPPURL != "http://127.0.0.1:1/mpp/inference" || sc.Agents[1].MPPURL != "" ||
		sc.Agents[0].ReceiptKey == "" || !strings.Contains(out.String(), sc.Agents[0].ReceiptKey) || sc.Agents[1].ReceiptKey != "" {
		t.Fatalf("server config %+v %v", sc.Agents, err)
	}
	for _, bad := range []string{
		`{"agent":"echo","operator":"op","facilitator":"f","receiptKeyFile":"r","llm":{"baseURL":"b","model":"m"}}`,
		`{"operator":"nope","facilitator":"f","receiptKeyFile":"r","llm":{"baseURL":"b","model":"m"}}`,
		`{"operator":"op","receiptKeyFile":"r","llm":{"baseURL":"b","model":"m"}}`,
		`{"operator":"op","facilitator":"f","receiptKeyFile":"r","llm":{"model":"m"}}`,
		`{"operator":"op","facilitator":"f","receiptKeyFile":"r","llm":{"baseURL":"b","model":"m","apiKeyEnv":"E","apiKeyFile":"k"}}`,
		`{"operator":"op","facilitator":"f","receiptKeyFile":"r","holdWindow":"4m","llm":{"baseURL":"b","model":"m"}}`,
	} {
		if _, err := loadConfig(writeConfig(t, cfg(bad))); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	os.Chmod(filepath.Join(dir, "llm.key"), 0o644)
	if _, err := c.inferConfig(); err == nil {
		t.Fatal("world-readable api key file accepted")
	}
}

func TestERC8004Config(t *testing.T) {
	const reg = "eip155:84532:0x8004A818BFB912233c491871b3d84c89A494BD9e"
	base := `{"listen":"l","rpc":"r","chainId":"dev","namespace":"g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5","agents":[{"name":"echo","realm":"gno.land/r/x/echo"},{"name":"names","realm":"gno.land/r/x/names"},{"name":"ap","realm":"gno.land/r/x/b","kind":"approvals"}],"signers":{"k":{"mnemonicFile":"m"}},"clients":[{"name":"c","signer":"k","tokenEnv":"T"}],"erc8004":`
	for _, tc := range []struct {
		e  string
		ok bool
	}{
		{`{"registry":"` + reg + `","agents":{"echo":11038}}`, true},
		{`{"registry":"0x8004"}`, false},
		{`{"registry":"` + reg + `","agents":{"nope":1}}`, false},
		{`{"registry":"` + reg + `","agents":{"ap":1}}`, false},
		{`{"registry":"` + reg + `","agents":{"echo":0}}`, false},
		{`{"registry":"` + reg + `","agents":{"echo":5,"names":5}}`, false},
		{`{"registry":"eip155:1:0x8004A818BFB912233c491871b3d84c89A494BD9e"}`, false},
	} {
		p := filepath.Join(t.TempDir(), "c.json")
		os.WriteFile(p, []byte(base+tc.e+`}`), 0o600)
		c, err := loadConfig(p)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.e, err)
		}
		if err == nil && c.ERC8004.AgentsRealm != "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0" {
			t.Errorf("agentsRealm %q", c.ERC8004.AgentsRealm)
		}
	}
	p := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(p, []byte(strings.Replace(base, `"agents":[`, `"escrow":"gno.land/r/{ns}/behalf/v1","agents":[`, 1)+`{"registry":"`+reg+`"}}`), 0o600)
	if c, err := loadConfig(p); err != nil || c.ERC8004.AgentsRealm != "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v1" {
		t.Errorf("v1 escrow: %v", err)
	}
}

func TestWarnLocalRPC(t *testing.T) {
	for _, tc := range []struct {
		rpc, base string
		warn      bool
	}{
		{"http://127.0.0.1:26657", "https://behalf.example.org", true},
		{"http://10.0.0.5:26657", "https://behalf.example.org", true},
		{"http://127.0.0.1:26657", "http://127.0.0.1:8090", false},
		{"https://rpc.example.org", "https://behalf.example.org", false},
	} {
		var b strings.Builder
		warnLocalRPC(slog.New(slog.NewTextHandler(&b, nil)), &web.Config{App: &web.App{RPCPublic: tc.rpc}}, tc.base)
		if got := strings.Contains(b.String(), "rpcPublic"); got != tc.warn {
			t.Errorf("%s vs %s: warned %v", tc.rpc, tc.base, got)
		}
	}
}

// gnodev's test1, public.
const test1Mnemonic = "source bonus chronic canvas draft south burst lottery vacant surface solve popular case indicate oppose farm nothing bullet exhibit title speed wink action roast"

func TestManagedSignerConfig(t *testing.T) {
	const ns = "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"
	cfg := func(signers, clients, extra string) string {
		return `{"listen":"127.0.0.1:1","rpc":"r","chainId":"dev","escrow":"gno.land/r/` + ns + `/behalf/v0","agents":[{"name":"a","realm":"gno.land/r/x/a"}],
			"signers":{` + signers + `},"clients":[` + clients + `]` + extra + `}`
	}
	const m = `"bot":{"sessionFile":"sessions/bot.json","managed":true}`
	const c1 = `{"name":"bot","label":"Demo bot","signer":"bot","tokenEnv":"T"}`
	for name, bad := range map[string]string{
		"noFile":   cfg(`"bot":{"mnemonicFile":"m","managed":true}`, c1, ""),
		"shared":   cfg(m, c1+`,{"name":"bot2","signer":"bot","tokenEnv":"U"}`, ""),
		"master":   cfg(m+`,"k":{"mnemonicFile":"m"}`, c1, `,"sessions":{"master":"bot"}`),
		"reclaim":  cfg(m, c1, `,"reclaim":{"signer":"bot"}`),
		"badName":  cfg(m, `{"name":"bot one","signer":"bot","tokenEnv":"T"}`, ""),
		"noNsHere": strings.Replace(cfg(m, c1, ""), "gno.land/r/"+ns+"/behalf/v0", "gno.land/r/x/behalf/v0", 1),
	} {
		if _, err := loadConfig(writeConfig(t, bad)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	p := writeConfig(t, cfg(m+`,"k":{"mnemonicFile":"m"}`, c1+`,{"name":"c","signer":"k","tokenEnv":"U"}`, ""))
	c, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(filepath.Dir(p), "m"), []byte(test1Mnemonic), 0o600)
	t.Setenv("T", "a-token-of-16-chars")
	t.Setenv("U", "another-token-of-16")
	if limit, err := c.managedSpend(); err != nil || limit != (10*(session.StorageAuthorize+100_000)+2*(session.StorageApproval+100_000)+20*300_000)*120/100 {
		t.Fatalf("spend %d %v", limit, err)
	}
	mgr, err := c.sessionManager(nil, nil, slog.Default())
	if err != nil || mgr == nil {
		t.Fatal(err)
	}
	if ag := mgr.Agents(""); len(ag) != 1 || ag[0].Name != "bot" || ag[0].Label != "Demo bot" || ag[0].Bound {
		t.Fatalf("%+v", ag)
	}
	sc, err := c.serverConfig(mgr)
	if err != nil || len(sc.Clients) != 2 || !sc.Clients[0].Managed || !sc.Clients[0].Signer.Key().IsZero() || sc.Clients[1].Managed {
		t.Fatalf("%+v %v", sc.Clients, err)
	}
	if _, err := c.serverConfig(nil); err == nil {
		t.Fatal("managed client without a manager")
	}
}

func TestSessionUnbind(t *testing.T) {
	const ns = "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"
	p := writeConfig(t, `{"listen":"127.0.0.1:1","rpc":"r","chainId":"dev","escrow":"gno.land/r/`+ns+`/behalf/v0","agents":[{"name":"a","realm":"gno.land/r/x/a"}],
		"signers":{"bot":{"sessionFile":"sessions/bot.json","managed":true}},"clients":[{"name":"bot","signer":"bot","tokenEnv":"T"}]}`)
	dir := filepath.Join(filepath.Dir(p), "sessions")
	os.MkdirAll(filepath.Join(dir, "bot.pending"), 0o700)
	key := `{"name":"bot","master":"` + ns + `","address":"g1x","expiresAt":1800000000}`
	os.WriteFile(filepath.Join(dir, "bot.json"), []byte(key), 0o600)
	os.WriteFile(filepath.Join(dir, "bot.pending", "g1y.json"), []byte(key), 0o600)
	var out, errb strings.Builder
	if code := sessionUnbind([]string{"-config", p, "-name", "bot"}, &out, &errb); code != 2 || !strings.Contains(out.String(), "would delete") {
		t.Fatalf("dry run %d: %s %s", code, out.String(), errb.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "bot.json")); err != nil {
		t.Fatal("dry run deleted")
	}
	out.Reset()
	if code := sessionUnbind([]string{"-config", p, "-name", "bot", "-yes"}, &out, &errb); code != 0 || strings.Count(out.String(), "deleted ") != 2 {
		t.Fatalf("unbind %d: %s %s", code, out.String(), errb.String())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left %v", entries)
	}
	if code := sessionUnbind([]string{"-config", p, "-name", "nope", "-yes"}, &out, &errb); code != 2 {
		t.Fatal("unknown client accepted")
	}
}

// The demo needs a managed client, the inference service and the app.
func TestDemoConfig(t *testing.T) {
	const ns = "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"
	cfg := func(demo, inference, app string) string {
		return `{"listen":"127.0.0.1:1","rpc":"r","chainId":"dev","escrow":"gno.land/r/` + ns + `/behalf/v0",
			"agents":[{"name":"inference","realm":"gno.land/r/x/inf","paid":true}],
			"signers":{"bot":{"sessionFile":"sessions/bot.json","managed":true},"k":{"mnemonicFile":"m"}},
			"clients":[{"name":"bot","signer":"bot","tokenEnv":"T"},{"name":"plain","signer":"k","tokenEnv":"U"}]` +
			inference + app + `,"demo":` + demo + `}`
	}
	const inf = `,"inference":{"operator":"k","facilitator":"http://f","receiptKeyFile":"r.key","llm":{"baseURL":"http://l","model":"m"}}`
	const app = `,"web":{"gnoweb":"http://w","app":{"enabled":true}}`
	for name, bad := range map[string]string{
		"plainClient": cfg(`{"enabled":true,"client":"plain"}`, inf, app),
		"unknown":     cfg(`{"enabled":true,"client":"nope"}`, inf, app),
		"noInference": cfg(`{"enabled":true,"client":"bot"}`, "", app),
		"noApp":       cfg(`{"enabled":true,"client":"bot"}`, inf, `,"web":{"gnoweb":"http://w"}`),
		"badPayee":    cfg(`{"enabled":true,"client":"bot","payee":"bob"}`, inf, app),
		"negative":    cfg(`{"enabled":true,"client":"bot","perHour":-1}`, inf, app),
		"overBudget":  cfg(`{"enabled":true,"client":"bot","perHour":11}`, inf, app),
		"badOwner":    cfg(`{"enabled":true,"client":"bot","owners":["bob"]}`, inf, app),
		"badInject":   cfg(`{"enabled":true,"client":"bot","injectionPayee":"gno.land/r/x"}`, inf, app),
		"longKey":     cfg(`{"enabled":true,"client":"bot","keyTTL":"35100h"}`, inf, app),
	} {
		if _, err := loadConfig(writeConfig(t, bad)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for _, ok := range []string{
		cfg(`{"enabled":true,"client":"bot","payee":"`+ns+`","perHour":10,"owners":["`+ns+`"]}`, inf, app),
		cfg(`{"enabled":false,"client":"plain"}`, "", ""),
	} {
		if _, err := loadConfig(writeConfig(t, ok)); err != nil {
			t.Errorf("rejected: %v", err)
		}
	}
	c, err := loadConfig(writeConfig(t, cfg(`{"enabled":true,"client":"bot","owners":["`+ns+`"],"keyTTL":"336h"}`, inf, app)))
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := c.sessionManager(nil, nil, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if ag := mgr.Agents(""); len(ag) != 1 || ag[0].OwnerMaxTTLSeconds != 336*3600 || len(ag[0].Owners) != 1 || ag[0].Owners[0] != ns || ag[0].MaxTTLSeconds != 86400 ||
		!ag[0].PerOwner || !ag[0].OwnersOnly {
		t.Fatalf("%+v", ag)
	}
	// openBinding: any owner binds its own key.
	c, err = loadConfig(writeConfig(t, cfg(`{"enabled":true,"client":"bot","owners":["`+ns+`"],"openBinding":true}`, inf, app)))
	if err != nil {
		t.Fatal(err)
	}
	if mgr, err = c.sessionManager(nil, nil, slog.Default()); err != nil {
		t.Fatal(err)
	}
	if ag := mgr.Agents(""); !ag[0].PerOwner || ag[0].OwnersOnly {
		t.Fatalf("open: %+v", ag)
	}
}
