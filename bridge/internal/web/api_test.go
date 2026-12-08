package web

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/secp256k1"
	"github.com/gnolang/gno/tm2/pkg/std"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
)

const other = "g1u7y667z64x2h7vc6fmpcprgey4ck233jaww9zq"

func grantJSON(id, parent, root int, owner string, children string, deposit, paid, held int) string {
	return `{"id":` + itoa(id) + `,"owner":"` + owner + `","agent":"` + agentKey + `","keyType":"session","approver":"` + approver +
		`","parent":` + itoa(parent) + `,"root":` + itoa(root) + `,"rules":"budget=10;payees=` + owner + `;period=day","spent":0,"periodSpent":0,"periodCount":0` +
		`,"deposit":` + itoa(deposit) + `,"paid":` + itoa(paid) + `,"held":` + itoa(held) + `,"revoked":false,"children":[` + children +
		`],"expires":0,"ap2Mandate":"","ap2Verifier":"","ap2Live":""}`
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func ev(typ string, h int64, attrs ...string) events.Event {
	m := map[string]string{}
	for i := 0; i+1 < len(attrs); i += 2 {
		m[attrs[i]] = attrs[i+1]
	}
	return events.Event{Type: typ, PkgPath: escrow, Attrs: m, Height: h}
}

type apiFixture struct {
	c    *fakeChain
	feed *fakeFeed
	h    http.Handler
	now  *time.Time
	pub  crypto.PubKey
}

func newAPI(t *testing.T, rl RateLimit) *apiFixture {
	t.Helper()
	pub := secp256k1.GenPrivKey().PubKey()
	ownerAddr, _ := crypto.AddressFromBech32(owner)
	limit, _ := std.ParseCoins("5000000ugnot")
	used, _ := std.ParseCoins("12345ugnot")
	c := &fakeChain{
		height: 1000,
		grants: map[string]string{
			"3": grantJSON(3, 0, 3, owner, "5", 10000000, 1000000, 2000000),
			"5": grantJSON(5, 3, 3, owner, "7", 0, 0, 0),
			"7": grantJSON(7, 5, 3, owner, "", 0, 0, 0),
			"9": grantJSON(9, 0, 9, other, "", 1, 0, 0),
		},
		holds: map[string]string{
			"3/a": `{"id":"3/a","grant":5,"payee":"` + other + `","amount":100,"paymentId":"a","deadline":5,"ref":"","state":"held","at":1}`,
		},
		renders: map[string]string{
			"hold/3/a/receipt.json": `{"payment_id":"3/a","reference":"a","status":"held","amount":100,"payee":"` + other + `","grant":5,"iat":1,"psp_confirmation_id":""}`,
		},
		tasks: map[string]string{"3.pay-1.1": task("3.pay-1.1", "3", "TASK_STATE_INPUT_REQUIRED", "", other, 100, 5)},
		sessions: []chain.Session{
			{Address: pub.Address(), PubKey: pub, Master: ownerAddr, ExpiresAt: now.Add(time.Hour).Unix(), SpendLimit: limit, SpendUsed: used, AllowPaths: []string{"vm/exec:gno.land/r/" + owner}},
			{Address: crypto.AddressFromPreimage([]byte("x")), Master: ownerAddr, ExpiresAt: now.Add(-time.Hour).Unix()},
		},
	}
	feed := &fakeFeed{indexed: 1000, history: []events.Event{
		ev("GrantOpened", 10, "id", "3", "owner", owner, "agent", agentKey),
		ev("GrantOpened", 11, "id", "9", "owner", other, "agent", agentKey),
		ev("GrantOpened", 12, "id", "11", "owner", owner, "agent", agentKey),
		ev("HoldAuthorized", 20, "hold", "3/a", "grant", "5", "payee", other, "amount", "100", "paymentId", "a"),
		ev("HoldAuthorized", 21, "hold", "3/b", "grant", "3", "payee", other, "amount", "200", "paymentId", "b"),
		ev("HoldCaptured", 22, "hold", "3/b", "grant", "3", "payee", other, "amount", "200", "paymentId", "b"),
		ev("HoldAuthorized", 23, "hold", "9/x", "grant", "9", "payee", other, "amount", "1", "paymentId", "x"),
	}}
	if rl.Burst == 0 {
		rl = RateLimit{PerSecond: 1000, Burst: 1000}
	}
	clock := now
	s, err := New(c, feed, Config{
		BaseURL: "https://bridge.example", Escrow: escrow, Gnoweb: "https://gnoweb.example",
		App: &App{RPCPublic: "http://127.0.0.1:26657", ReadLimit: rl}, RateLimit: rl,
		Managed: func(a string) bool { return a == pub.Address().String() },
		Now:     func() time.Time { return clock },
	})
	if err != nil {
		t.Fatal(err)
	}
	return &apiFixture{c: c, feed: feed, h: s.Handler(), now: &clock, pub: pub}
}

func decode[T any](t *testing.T, body string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return v
}

func TestAPIGrantsTree(t *testing.T) {
	f := newAPI(t, RateLimit{})
	code, body, hdr := get(t, f.h, "/api/grants?owner="+owner)
	if code != 200 || hdr.Get("Content-Type") != "application/json" || hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v %s", code, hdr, body)
	}
	got := decode[struct {
		Owner  string
		Height int64
		Grants []grantRef
	}](t, body)
	want := []grantRef{{"3", "3", "0", 0}, {"5", "3", "3", 1}, {"7", "3", "5", 2}}
	if got.Owner != owner || got.Height != 1000 || len(got.Grants) != 3 {
		t.Fatalf("%+v", got)
	}
	for i, g := range want {
		if got.Grants[i] != g {
			t.Errorf("grant %d: %+v want %+v", i, got.Grants[i], g)
		}
	}

	// Cached within the TTL, then rescanned incrementally, never past the
	// height the indexer holds in full.
	calls := f.c.calls
	get(t, f.h, "/api/grants?owner="+owner)
	if f.c.calls != calls || len(f.feed.ranges) != 1 || f.feed.ranges[0] != [2]int64{1, 1000} {
		t.Fatalf("not cached: calls %d->%d ranges %v", calls, f.c.calls, f.feed.ranges)
	}
	*f.now = f.now.Add(listTTL)
	f.c.height, f.feed.indexed = 1010, 1004
	f.c.grants["13"] = grantJSON(13, 0, 13, owner, "", 1, 0, 0)
	f.feed.history = append(f.feed.history,
		ev("GrantOpened", 1003, "id", "9", "owner", owner, "agent", agentKey),
		ev("GrantOpened", 1008, "id", "13", "owner", owner, "agent", agentKey))
	_, body, _ = get(t, f.h, "/api/grants?owner="+owner)
	if r := f.feed.ranges[len(f.feed.ranges)-1]; r != [2]int64{1001, 1004} {
		t.Fatalf("rescan range %v", r)
	}
	// 9 belongs to other on chain: the event's owner attr alone never lists it.
	if strings.Contains(body, `"id":"9"`) || strings.Contains(body, `"id":"13"`) {
		t.Fatalf("listed another owner's or a not yet indexed grant: %s", body)
	}
	// The indexer catches up: the block it lagged on is scanned, not skipped.
	*f.now = f.now.Add(listTTL)
	f.feed.indexed = 1010
	_, body, _ = get(t, f.h, "/api/grants?owner="+owner)
	if r := f.feed.ranges[len(f.feed.ranges)-1]; r != [2]int64{1005, 1010} || !strings.Contains(body, `"id":"13"`) {
		t.Fatalf("catch-up range %v: %s", r, body)
	}

	// Roots opened before the lookback window are dropped.
	*f.now = f.now.Add(listTTL)
	f.c.height = 1008 + 99999
	f.feed.indexed = f.c.height
	_, body, _ = get(t, f.h, "/api/grants?owner="+owner)
	if strings.Contains(body, `"id":"3"`) || !strings.Contains(body, `"id":"13"`) {
		t.Fatalf("lookback prune: %s", body)
	}

	_, body, _ = get(t, f.h, "/api/grants?owner="+other)
	if g := decode[struct{ Grants []grantRef }](t, body).Grants; len(g) != 0 {
		t.Fatalf("other after prune: %s", body)
	}
	_, body, _ = get(t, f.h, "/api/grants?owner=g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5")
	if !strings.Contains(body, `"grants":[`) {
		t.Fatal(body)
	}
}

func TestAPIBadInput(t *testing.T) {
	f := newAPI(t, RateLimit{})
	for _, p := range []string{
		"/api/grants", "/api/grants?owner=nope", "/api/grants?owner=" + strings.ToUpper(owner),
		"/api/grants/0", "/api/grants/01", "/api/grants/x", "/api/grants/18446744073709551616",
		"/api/holds", "/api/holds?grant=-1",
		"/api/holds/x/a", "/api/holds/3/a%20b", "/api/holds/3/" + strings.Repeat("a", 65), "/api/holds/0/a/receipt",
		"/api/tasks/3", "/api/tasks/3.x", "/api/tasks/x.p.1", "/api/tasks/3.p%2F.1",
		"/api/sessions", "/api/sessions?account=" + owner + "x",
	} {
		code, body, _ := get(t, f.h, p)
		if code != 400 || !strings.Contains(body, `"error"`) {
			t.Errorf("%s: %d %s", p, code, body)
		}
	}
	if f.c.calls != 0 {
		t.Fatalf("bad input reached the chain %d times", f.c.calls)
	}
}

func TestAPIGrant(t *testing.T) {
	f := newAPI(t, RateLimit{})
	for _, id := range []string{"3", "5"} {
		code, body, _ := get(t, f.h, "/api/grants/"+id)
		g := decode[map[string]any](t, body)
		if code != 200 || g["free"] != float64(7000000) || g["id"] != float64(must(id)) || g["rules"] == nil || g["ap2Live"] != "" {
			t.Errorf("%s: %d %s", id, code, body)
		}
	}
	if code, body, _ := get(t, f.h, "/api/grants/99"); code != 404 || body != `{"gone":true}` {
		t.Fatalf("%d %s", code, body)
	}
}

func must(s string) int {
	var n int
	json.Unmarshal([]byte(s), &n)
	return n
}

func TestAPIHolds(t *testing.T) {
	f := newAPI(t, RateLimit{})
	code, body, _ := get(t, f.h, "/api/holds?grant=5")
	type entry struct {
		Key, Grant, LastEvent string
		Height                int64
		Hold                  map[string]any
	}
	got := decode[struct {
		Root  string
		Holds []entry
	}](t, body)
	if code != 200 || got.Root != "3" || len(got.Holds) != 2 {
		t.Fatalf("%d %s", code, body)
	}
	a, b := got.Holds[0], got.Holds[1]
	if a.Key != "3/a" || a.LastEvent != "HoldAuthorized" || a.Hold["state"] != "held" || a.Grant != "5" {
		t.Errorf("open hold %+v", a)
	}
	if b.Key != "3/b" || b.LastEvent != "HoldCaptured" || b.Hold != nil || b.Height != 22 {
		t.Errorf("settled hold %+v", b)
	}
	if code, body, _ := get(t, f.h, "/api/holds?grant=99"); code != 404 || body != `{"gone":true}` {
		t.Fatalf("%d %s", code, body)
	}

	code, body, _ = get(t, f.h, "/api/holds/3/a")
	if code != 200 || decode[map[string]any](t, body)["paymentId"] != "a" {
		t.Fatalf("%d %s", code, body)
	}
	code, body, _ = get(t, f.h, "/api/holds/3/a/receipt")
	if code != 200 || decode[map[string]any](t, body)["payment_id"] != "3/a" {
		t.Fatalf("%d %s", code, body)
	}
	for _, p := range []string{"/api/holds/3/b", "/api/holds/3/b/receipt"} {
		if code, body, _ := get(t, f.h, p); code != 404 || body != `{"gone":true}` {
			t.Errorf("%s: %d %s", p, code, body)
		}
	}
}

func TestAPITask(t *testing.T) {
	f := newAPI(t, RateLimit{})
	code, body, _ := get(t, f.h, "/api/tasks/3.pay-1.1")
	if code != 200 || decode[taskStatus](t, body).ID != "3.pay-1.1" {
		t.Fatalf("%d %s", code, body)
	}
	if code, body, _ := get(t, f.h, "/api/tasks/3.pay-2.1"); code != 404 || body != `{"gone":true}` {
		t.Fatalf("%d %s", code, body)
	}
}

func TestAPISessions(t *testing.T) {
	f := newAPI(t, RateLimit{})
	code, body, _ := get(t, f.h, "/api/sessions?account="+owner)
	got := decode[struct {
		Account  string
		Sessions []sessionOut
	}](t, body)
	if code != 200 || got.Account != owner || len(got.Sessions) != 2 {
		t.Fatalf("%d %s", code, body)
	}
	s, x := got.Sessions[0], got.Sessions[1]
	pk := f.pub.(secp256k1.PubKeySecp256k1)
	wantAny := base64.StdEncoding.EncodeToString(append([]byte{0x0a, 0x21}, pk[:]...))
	if s.Address != f.pub.Address().String() || s.PubKey == nil || s.PubKey.TypeURL != "/tm.PubKeySecp256k1" || s.PubKey.Value != wantAny ||
		!s.BridgeManaged || s.Expired || s.SpendLimit != "5000000ugnot" || s.SpendUsed != "12345ugnot" || len(s.AllowPaths) != 1 {
		t.Errorf("session %+v", s)
	}
	if x.PubKey != nil || x.BridgeManaged || !x.Expired || x.AllowPaths == nil {
		t.Errorf("expired session %+v", x)
	}
	if strings.Contains(strings.ToLower(body), "mnemonic") || strings.Contains(strings.ToLower(body), "priv") {
		t.Fatalf("secret-looking field: %s", body)
	}
	_, body, _ = get(t, f.h, "/api/sessions?account="+other)
	if !strings.Contains(body, `"sessions":[]`) {
		t.Fatal(body)
	}
}

func TestAPIChainDown(t *testing.T) {
	f := newAPI(t, RateLimit{})
	f.c.err = errors.New("dial tcp 10.0.0.1:26657: secret internals")
	for _, p := range []string{"/api/grants?owner=" + owner, "/api/grants/3", "/api/holds?grant=3", "/api/holds/3/a", "/api/holds/3/a/receipt", "/api/tasks/3.pay-1.1", "/api/sessions?account=" + owner, "/api/txs?hash=" + strings.Repeat("ab", 32)} {
		code, body, _ := get(t, f.h, p)
		if code != http.StatusBadGateway || body != `{"error":"chain unavailable"}` {
			t.Errorf("%s: %d %s", p, code, body)
		}
	}
}

func TestAPIRateLimited(t *testing.T) {
	f := newAPI(t, RateLimit{PerSecond: 0.01, Burst: 3})
	for i := range 3 {
		if code, _, _ := get(t, f.h, "/api/grants/3"); code != 200 {
			t.Fatalf("request %d: %d", i, code)
		}
	}
	for _, p := range []string{"/api/grants/3", "/api/grants?owner=" + owner, "/api/holds/3/a", "/api/tasks/3.pay-1.1", "/api/sessions?account=" + owner} {
		if code, _, hdr := get(t, f.h, p); code != http.StatusTooManyRequests || hdr.Get("Retry-After") == "" {
			t.Errorf("%s: %d", p, code)
		}
	}
}

func TestAPITx(t *testing.T) {
	f := newAPI(t, RateLimit{})
	refused := base64.StdEncoding.EncodeToString(make([]byte, 32))
	hb := make([]byte, 32)
	hb[0] = 0xab
	failed := base64.StdEncoding.EncodeToString(hb)
	f.c.txs = map[string]*chain.TxStatus{
		refused: {Height: 42, Data: []byte("(\"expired\" string)\n\n")},
		failed:  {Height: 43, Err: &chain.TxError{Phase: "deliver", Log: "behalf: amount exceeds free funds"}},
	}
	code, body, _ := get(t, f.h, "/api/txs?hash="+url.QueryEscape(refused))
	if code != 200 || body != `{"hash":"`+refused+`","height":42,"failed":false,"value":"expired"}` {
		t.Fatalf("%d %s", code, body)
	}
	code, body, _ = get(t, f.h, "/api/txs?hash=ab"+strings.Repeat("00", 31))
	if code != 200 || !strings.Contains(body, `"failed":true`) || strings.Contains(body, "value") {
		t.Fatalf("hex: %d %s", code, body)
	}
	hb[0] = 1
	if code, body, _ := get(t, f.h, "/api/txs?hash="+hex.EncodeToString(hb)); code != 404 || body != `{"gone":true}` {
		t.Fatalf("unknown: %d %s", code, body)
	}
	for _, h := range []string{"", "abc", strings.Repeat("0", 63), base64.StdEncoding.EncodeToString(make([]byte, 31))} {
		if code, _, _ := get(t, f.h, "/api/txs?hash="+url.QueryEscape(h)); code != 400 {
			t.Errorf("%q: %d", h, code)
		}
	}
}
