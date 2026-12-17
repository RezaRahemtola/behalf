package web

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/std"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/session"
)

// sessChain is the chain of session.Manager: every master's sessions.
type sessChain struct {
	*fakeChain
	mu  sync.Mutex
	now time.Time
	ss  map[crypto.Address][]chain.Session
}

func (c *sessChain) Sessions(_ context.Context, m crypto.Address) ([]chain.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]chain.Session(nil), c.ss[m]...), nil
}

func (c *sessChain) BlockTime(context.Context) (time.Time, error) { return c.now, nil }

func (c *sessChain) Broadcast(context.Context, chain.Signer, chain.TxOpts, ...std.Msg) ([]byte, string, error) {
	return nil, "", errors.New("not used")
}

// sign is the owner's wallet registering a prepared key as prepared.
func (c *sessChain) sign(t *testing.T, master string, p prepareOut) {
	t.Helper()
	m, _ := crypto.AddressFromBech32(master)
	pub, err := crypto.PubKeyFromBech32(p.PubKey)
	if err != nil {
		t.Fatal(err)
	}
	limit, _ := std.ParseCoins(p.SpendLimit)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ss[m] = append(c.ss[m], chain.Session{Address: pub.Address(), PubKey: pub, Master: m, ExpiresAt: p.ExpiresAt, AllowPaths: p.AllowPaths, SpendLimit: limit})
}

func (c *sessChain) revokeAll(master string) {
	m, _ := crypto.AddressFromBech32(master)
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.ss, m)
}

type sessFixture struct {
	c     *sessChain
	h     http.Handler
	dir   string
	binds map[string]chain.Signer
	seen  []string // every response body
}

func newSessions(t *testing.T) *sessFixture {
	t.Helper()
	f := &sessFixture{c: &sessChain{fakeChain: &fakeChain{height: 1}, now: now, ss: map[crypto.Address][]chain.Session{}}, dir: t.TempDir(), binds: map[string]chain.Signer{}}
	m, err := session.NewManager(session.ManagerConfig{
		Chain: f.c, ChainID: "dev", Namespace: owner, SpendLimit: 4_000_000,
		Agents: []session.ManagedAgent{{Name: "bridge-agent", Label: "Bridge agent", File: filepath.Join(f.dir, "bridge-agent.json")}},
		Bind:   func(n string, s, _ chain.Signer) error { f.binds[n] = s; return nil },
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(f.c, nil, Config{
		BaseURL: "https://bridge.example", Escrow: escrow, Gnoweb: "https://gnoweb.example",
		App: &App{RPCPublic: "http://127.0.0.1:26657"}, RateLimit: RateLimit{PerSecond: 1000, Burst: 1000},
		BridgeAgents: m, Now: func() time.Time { return now },
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.h = s.Handler()
	return f
}

func (f *sessFixture) post(t *testing.T, path, origin, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	req.RemoteAddr = "198.51.100.7:1234"
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	f.seen = append(f.seen, rec.Body.String())
	return rec.Code, rec.Body.String()
}

func (f *sessFixture) prepare(t *testing.T, master string) (int, string) {
	exp := strconv.FormatInt(now.Add(12*time.Hour).Unix(), 10)
	return f.post(t, "/api/sessions/prepare", "https://bridge.example", `{"agent":"bridge-agent","master":"`+master+`","expiresAt":`+exp+`}`)
}

func (f *sessFixture) commit(t *testing.T, address string) (int, string) {
	return f.post(t, "/api/sessions/commit", "https://bridge.example", `{"agent":"bridge-agent","address":"`+address+`"}`)
}

// noSecrets fails when any response carried a key file's secret.
func (f *sessFixture) noSecrets(t *testing.T) {
	t.Helper()
	var secrets []string
	filepath.Walk(f.dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			if kf, err := session.ReadKeyFile(p); err == nil {
				secrets = append(secrets, kf.Mnemonic)
			}
		}
		return nil
	})
	if len(secrets) == 0 {
		t.Fatal("no key files")
	}
	for _, b := range f.seen {
		if strings.Contains(strings.ToLower(b), "mnemonic") {
			t.Fatalf("response names a mnemonic: %s", b)
		}
		for _, s := range secrets {
			if strings.Contains(b, strings.Fields(s)[0]+" "+strings.Fields(s)[1]) {
				t.Fatalf("response carries a key: %s", b)
			}
		}
	}
}

func TestSessionsPrepareCommit(t *testing.T) {
	f := newSessions(t)
	_, body, _ := get(t, f.h, "/api/config")
	cfg := decode[struct{ BridgeAgents []session.AgentInfo }](t, body)
	if len(cfg.BridgeAgents) != 1 || cfg.BridgeAgents[0].Bound || cfg.BridgeAgents[0].Label != "Bridge agent" {
		t.Fatalf("config %s", body)
	}
	code, body := f.prepare(t, owner)
	if code != 200 {
		t.Fatalf("prepare %d %s", code, body)
	}
	p := decode[prepareOut](t, body)
	raw, _ := base64.StdEncoding.DecodeString(p.Any.Value)
	pub, _ := crypto.PubKeyFromBech32(p.PubKey)
	if p.Master != owner || p.Any.TypeURL != "/tm.PubKeySecp256k1" || len(raw) != 35 || pub.Address().String() != p.Address ||
		len(p.AllowPaths) != 1 || p.AllowPaths[0] != "vm/exec:gno.land/r/"+owner || p.SpendLimit != "4000000ugnot" ||
		p.ExpiresAt != now.Add(12*time.Hour).Unix() {
		t.Fatalf("prepared %+v", p)
	}
	if code, body := f.commit(t, p.Address); code != 409 || !strings.Contains(body, `"code":"not_on_chain"`) {
		t.Fatalf("commit before the tx: %d %s", code, body)
	}
	f.c.sign(t, owner, p)
	code, body = f.commit(t, p.Address)
	if code != 200 {
		t.Fatalf("commit %d %s", code, body)
	}
	if info := decode[session.AgentInfo](t, body); !info.Bound || info.Address != p.Address || info.Master != owner {
		t.Fatalf("%+v", info)
	}
	if s := f.binds["bridge-agent"]; s.Key().String() != p.Address || s.Caller().String() != owner {
		t.Fatalf("bound %v", s)
	}
	_, body, _ = get(t, f.h, "/api/config")
	if cfg := decode[struct{ BridgeAgents []session.AgentInfo }](t, body); !cfg.BridgeAgents[0].Bound || cfg.BridgeAgents[0].Address != p.Address {
		t.Fatalf("config %s", body)
	}
	f.seen = append(f.seen, body)
	f.noSecrets(t)
}

// Review focus #2: while the owner's session is live, nobody (the owner
// included) can rebind the agent; once it is revoked, anyone can.
func TestSessionsRebind(t *testing.T) {
	f := newSessions(t)
	_, body := f.prepare(t, other)
	early := decode[prepareOut](t, body)
	_, body = f.prepare(t, owner)
	mine := decode[prepareOut](t, body)
	f.c.sign(t, owner, mine)
	if code, body := f.commit(t, mine.Address); code != 200 {
		t.Fatalf("commit %d %s", code, body)
	}
	for _, m := range []string{other, owner} {
		code, body := f.prepare(t, m)
		if code != 409 || !strings.Contains(body, `"code":"bound"`) || !strings.Contains(body, "bound to "+owner+"; its owner must revoke first") {
			t.Fatalf("prepare by %s while bound: %d %s", m, code, body)
		}
	}
	f.c.sign(t, other, early)
	if code, body := f.commit(t, early.Address); code != 409 || !strings.Contains(body, `"code":"bound"`) {
		t.Fatalf("commit while bound: %d %s", code, body)
	}
	if f.binds["bridge-agent"].Key().String() != mine.Address {
		t.Fatal("rebound while live")
	}
	f.c.revokeAll(owner)
	if code, body := f.commit(t, early.Address); code != 200 {
		t.Fatalf("commit after revoke: %d %s", code, body)
	}
	if s := f.binds["bridge-agent"]; s.Key().String() != early.Address || s.Caller().String() != other {
		t.Fatalf("bound %v", s)
	}
	f.noSecrets(t)
}

func TestSessionsRefusals(t *testing.T) {
	f := newSessions(t)
	const o = "https://bridge.example"
	for _, tc := range []struct {
		path, origin, body string
		code               int
	}{
		{"/api/sessions/prepare", "https://evil.example", `{"agent":"bridge-agent","master":"` + owner + `","ttlSeconds":60}`, 403},
		{"/api/sessions/prepare", o, `{"agent":"nope","master":"` + owner + `","ttlSeconds":60}`, 404},
		{"/api/sessions/prepare", o, `{"agent":"bridge-agent","master":"G1X","ttlSeconds":60}`, 400},
		{"/api/sessions/prepare", o, `{"agent":"bridge-agent","master":"` + owner + `","ttlSeconds":60,"expiresAt":5}`, 400},
		{"/api/sessions/prepare", o, `{"agent":"bridge-agent","master":"` + owner + `"}`, 400},
		{"/api/sessions/prepare", o, `{"agent":"bridge-agent","master":"` + owner + `","ttlSeconds":99999999}`, 400},
		{"/api/sessions/prepare", o, `{"agent":"bridge-agent","master":"` + owner + `","ttlSeconds":60,"extra":1}`, 400},
		{"/api/sessions/commit", "https://evil.example", `{"agent":"bridge-agent","address":"` + other + `"}`, 403},
		{"/api/sessions/commit", o, `{"agent":"bridge-agent","address":"` + other + `"}`, 404},
		{"/api/sessions/commit", o, `{"agent":"bridge-agent","address":"nope"}`, 400},
	} {
		if code, body := f.post(t, tc.path, tc.origin, tc.body); code != tc.code {
			t.Errorf("%s %s: %d %s", tc.path, tc.body, code, body)
		}
	}
	// Well-formed prepares have their own per-IP bucket (burst 5; the
	// unknown agent and 99999999 cases above spent two).
	n := 0
	for i := 0; i < 10; i++ {
		m := crypto.AddressFromPreimage([]byte{byte(i)}).String()
		code, body := f.post(t, "/api/sessions/prepare", o, `{"agent":"bridge-agent","master":"`+m+`","ttlSeconds":60}`)
		if code == 429 {
			if !strings.Contains(body, `"code":"rate_limited"`) {
				t.Fatalf("429 %s", body)
			}
			break
		}
		n++
	}
	if n != 3 {
		t.Fatalf("prepare not rate limited: %d passed", n)
	}
}

// A fifth waiting key from one IP is refused as busy, not by dropping one
// of the first four.
func TestSessionsPrepareBusy(t *testing.T) {
	f := newSessions(t)
	for i := 0; i < 4; i++ {
		if code, body := f.prepare(t, owner); code != 200 {
			t.Fatalf("prepare %d: %d %s", i, code, body)
		}
	}
	if code, body := f.prepare(t, owner); code != 429 || !strings.Contains(body, `"code":"busy"`) {
		t.Fatalf("fifth: %d %s", code, body)
	}
}

// A redraw names the key it supersedes, so it never counts toward the cap.
func TestSessionsPrepareReplaces(t *testing.T) {
	f := newSessions(t)
	var last string
	for i := 0; i < 4; i++ {
		code, body := f.prepare(t, owner)
		if code != 200 {
			t.Fatalf("prepare %d: %d %s", i, code, body)
		}
		last = decode[prepareOut](t, body).Address
	}
	exp := strconv.FormatInt(now.Add(12*time.Hour).Unix(), 10)
	code, body := f.post(t, "/api/sessions/prepare", "https://bridge.example",
		`{"agent":"bridge-agent","master":"`+owner+`","expiresAt":`+exp+`,"replaces":"`+last+`"}`)
	if code != 200 {
		t.Fatalf("redraw: %d %s", code, body)
	}
	if code, body := f.commit(t, last); code != 404 || !strings.Contains(body, `"code":"no_pending"`) {
		t.Fatalf("superseded key kept: %d %s", code, body)
	}
	if code, _ := f.post(t, "/api/sessions/prepare", "https://bridge.example",
		`{"agent":"bridge-agent","master":"`+owner+`","expiresAt":`+exp+`,"replaces":"nope"}`); code != 400 {
		t.Fatalf("bad replaces: %d", code)
	}
}
