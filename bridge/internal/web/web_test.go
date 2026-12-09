package web

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
	"behalf/bridge/internal/webpush"
)

const (
	escrow   = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
	owner    = "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"
	approver = "g1us8428u2a5satrlxzagqqa5m6vmuze025anjlj"
	agentKey = "g1manfred47kzduec920z88wfr64ylksmdcedlf5"
)

var now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

type fakeChain struct {
	mu       sync.Mutex
	tasks    map[string]string
	grants   map[string]string
	holds    map[string]string
	renders  map[string]string
	sessions []chain.Session
	txs      map[string]*chain.TxStatus
	height   int64
	err      error
	calls    int
	// times are block times by height; a missing height fails the lookup.
	times map[int64]time.Time
	// evals answers QEval "<pkg>.<expr>"; stats answers r/agents Stats by id.
	evals map[string]string
	stats map[string]string
}

func (f *fakeChain) BlockTimeAt(ctx context.Context, h int64) (time.Time, error) {
	f.mu.Lock()
	t, ok := f.times[h]
	f.mu.Unlock()
	// A zero time is a node that never answers.
	if ok && t.IsZero() {
		<-ctx.Done()
		return time.Time{}, ctx.Err()
	}
	if !ok {
		return time.Time{}, fmt.Errorf("no block %d", h)
	}
	return t, nil
}

// QEval serves GetGrant(<uint64>), which takes an unquoted number.
func (f *fakeChain) QEval(_ context.Context, pkg, expr string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	if v, ok := f.evals[pkg+"."+expr]; ok {
		return v, nil
	}
	id, ok := strings.CutPrefix(expr, "GetGrant(")
	if id, ok = strings.CutSuffix(id, ")"); !ok || pkg != escrow || !canonicalUint(id) {
		return "", fmt.Errorf("unexpected qeval %s.%s", pkg, expr)
	}
	if v, ok := f.grants[id]; ok {
		return v, nil
	}
	return "{}", nil
}

// QEvalCall serves GetTaskStatus(<string>).
func (f *fakeChain) QEvalCall(_ context.Context, pkg, fn string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	if fn == "Stats" && pkg == agentsRealm && len(args) == 1 {
		if v, ok := f.stats[args[0]]; ok {
			return v, nil
		}
		return "{}", nil
	}
	src, ok := map[string]map[string]string{"GetTaskStatus": f.tasks, "GetHold": f.holds}[fn]
	if pkg != escrow || !ok || len(args) != 1 {
		return "", fmt.Errorf("unexpected call %s.%s%v", pkg, fn, args)
	}
	if v, ok := src[args[0]]; ok {
		return v, nil
	}
	return "{}", nil
}

func (f *fakeChain) Render(_ context.Context, pkg, path string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	if v, ok := f.renders[path]; ok && pkg == escrow {
		return v, nil
	}
	return "not found", nil
}

func (f *fakeChain) TxResult(_ context.Context, hash string) (*chain.TxStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.txs[hash], nil
}

func (f *fakeChain) Height(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.height, f.err
}

func (f *fakeChain) Sessions(_ context.Context, master crypto.Address) ([]chain.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var out []chain.Session
	for _, s := range f.sessions {
		if s.Master == master {
			out = append(out, s)
		}
	}
	return out, nil
}

// task builds GetTaskStatus JSON as r/behalf renders it.
func task(id, grant, state, message, payee string, amount, deadline int64) string {
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	return `{"id":` + q(id) + `,"contextId":` + q(grant) + `,"status":{"state":` + q(state) + `,"timestamp":"2026-12-01T11:00:00Z","message":` + q(message) +
		`},"artifacts":[],"history":[],"metadata":{"gno":{"client":"` + agentKey + `","provider":` + q(escrow) +
		`,"skill":"approval","inputHash":"","inputURI":"","paymentId":"pay-1","deadline":` + fmt.Sprint(deadline) +
		`,"payee":` + q(payee) + `,"amount":` + fmt.Sprint(amount) + `}}}`
}

func newServer(t *testing.T, c Chain, feed Subscriber, push *Push) *Server {
	t.Helper()
	s, err := New(c, feed, Config{
		BaseURL: "https://bridge.example", Escrow: escrow, Gnoweb: "https://gnoweb.example",
		Gnotif: Gnotif{Server: "https://gnotif.example/onyx", Network: "onyx"}, Push: push,
		RateLimit: RateLimit{PerSecond: 1000, Burst: 1000}, Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func get(t *testing.T, h http.Handler, path string) (int, string, http.Header) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec.Code, rec.Body.String(), rec.Header()
}

func TestApprovalPageStates(t *testing.T) {
	const id = "1.pay-1.7"
	future, past := now.Add(90*time.Minute).Unix(), now.Add(-time.Minute).Unix()
	grants := map[string]string{"1": `{"id":1,"owner":"` + owner + `","agent":"` + agentKey + `","approver":"` + approver + `","root":1}`}
	cases := []struct {
		name, state, msg string
		deadline         int64
		status           int
		badge, contains  string
	}{
		{"pending", "TASK_STATE_INPUT_REQUIRED", "awaiting approval", future, 200, "Needs approval", "in 1 h 30 min"},
		{"pending past deadline", "TASK_STATE_INPUT_REQUIRED", "awaiting approval", past, 200, "Expired", "1 min ago"},
		{"pending within margin", "TASK_STATE_INPUT_REQUIRED", "awaiting approval", now.Add(3 * time.Second).Unix(), 200, "Expired", "in 3 s"},
		{"approved", "TASK_STATE_COMPLETED", "approved", future, 200, "Approved", "can now pay"},
		{"rejected", "TASK_STATE_REJECTED", "rejected", future, 200, "Rejected", "can’t be reused"},
		{"expired on chain", "TASK_STATE_CANCELED", "expired", past, 200, "Expired", "Deadline passed"},
		{"cancelled", "TASK_STATE_CANCELED", "cancelled by agent", future, 200, "Withdrawn", "Withdrawn by the agent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeChain{tasks: map[string]string{id: task(id, "1", tc.state, tc.msg, "g1payee", 1500000, tc.deadline)}, grants: grants}
			code, body, hdr := get(t, newServer(t, c, nil, nil).Handler(), "/a/1/"+id)
			if code != tc.status || !strings.Contains(body, tc.badge) || !strings.Contains(body, tc.contains) {
				t.Fatalf("%d\n%s", code, body)
			}
			for _, want := range []string{"1.5 <span>GNOT</span>", "<dd>1500000</dd>", approver, owner, agentKey, "g1payee", "pay-1", "UTC"} {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q", want)
				}
			}
			pending := tc.badge == "Needs approval"
			signable := strings.Contains(body, "func=Approve") || strings.Contains(body, "func=Reject") || strings.Contains(body, "-func Approve")
			if pending != signable {
				t.Fatalf("pending=%v but signable=%v\n%s", pending, signable, body)
			}
			if pending {
				for _, want := range []string{
					`href="https://gnoweb.example/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0$help&amp;func=Approve&amp;taskID=1.pay-1.7"`,
					`href="https://gnoweb.example/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0$help&amp;func=Reject&amp;taskID=1.pay-1.7"`,
					`<meta http-equiv="refresh" content="21">`,
				} {
					if !strings.Contains(body, want) {
						t.Errorf("missing %s", want)
					}
				}
			}
			if strings.Contains(body, "/app/approvals/") || !strings.Contains(body, `<a href="/notify">Notifications</a>`) {
				t.Errorf("app link without the app, or no notifications link")
			}
			if hdr.Get("Cache-Control") != "no-store" || !strings.Contains(hdr.Get("Content-Security-Policy"), "default-src 'none'") ||
				strings.Contains(hdr.Get("Content-Security-Policy"), "script-src") {
				t.Errorf("headers %v", hdr)
			}
			if strings.Contains(body, "<script") {
				t.Error("approval page has a script")
			}
		})
	}
}

func TestApprovalPageNotFound(t *testing.T) {
	const id = "1.pay-1.7"
	future := now.Add(time.Hour).Unix()
	c := &fakeChain{tasks: map[string]string{
		id:           task(id, "1", "TASK_STATE_INPUT_REQUIRED", "", "g1payee", 5, future),
		"1.pay-2.9":  task("1.pay-2.9", "2", "TASK_STATE_INPUT_REQUIRED", "", "g1payee", 5, future),
		"1.pay-3.10": task("1.pay-3.99", "1", "TASK_STATE_INPUT_REQUIRED", "", "g1payee", 5, future),
	}}
	h := newServer(t, c, nil, nil).Handler()
	for _, path := range []string{
		"/a/1/1.pay-1.6",    // stale seq: GetTaskStatus is {}
		"/a/1/1.gone.3",     // GC'd
		"/a/2/" + id,        // grant does not match the task
		"/a/1/1.pay-2.9",    // task of another grant
		"/a/1/1.pay-3.10",   // chain answered for another id
		"/a/01/" + id,       // non-canonical grant
		"/a/0/0.x.1",        // grant 0
		"/a/1/1.pay-1",      // no seq
		"/a/1/1..7",         // empty payment id
		"/a/1/x.pay-1.7",    // root not a number
		"/a/1/1.pay-1.07",   // non-canonical seq
		"/a/1/1.pay%2F1.7",  // '/' in payment id
		"/a/1/1.p%3Cb%3E.7", // '<' in payment id
		"/a/1/1." + strings.Repeat("a", 65) + ".7",
		"/a/99999999999999999999/1.x.1",
	} {
		code, body, _ := get(t, h, path)
		if code != http.StatusNotFound || !strings.Contains(body, "Approval request not found") || strings.Contains(body, "func=") {
			t.Errorf("%s: %d\n%s", path, code, body)
		}
	}
	before := c.calls
	get(t, h, "/a/1/1.p%3Cb%3E.7")
	get(t, h, "/a/abc/1.x.1")
	if c.calls != before {
		t.Error("malformed ids reached the chain")
	}
	c.err = errors.New("rpc down")
	if code, body, _ := get(t, h, "/a/1/"+id); code != http.StatusBadGateway || strings.Contains(body, "func=") || !strings.Contains(body, "Chain unavailable") {
		t.Fatalf("chain error: %d\n%s", code, body)
	}
}

func TestApprovalPageEscapes(t *testing.T) {
	const id = "1.x:y_z-1.2"
	evil := `"><script>alert(1)</script><a href="javascript:x">`
	c := &fakeChain{
		tasks:  map[string]string{id: task(id, "1", "TASK_STATE_INPUT_REQUIRED", "", evil, 1, now.Add(time.Hour).Unix())},
		grants: map[string]string{"1": `{"owner":"` + owner + `","approver":"<img src=x onerror=alert(1)>"}`},
	}
	code, body, _ := get(t, newServer(t, c, nil, nil).Handler(), "/a/1/"+id)
	if code != 200 {
		t.Fatal(code)
	}
	for _, bad := range []string{"<script>", "<img", `href="javascript`} {
		if strings.Contains(body, bad) {
			t.Errorf("unescaped %q", bad)
		}
	}
	if !strings.Contains(body, "&lt;script&gt;") || !strings.Contains(body, "taskID=1.x%3Ay_z-1.2") {
		t.Errorf("body\n%s", body)
	}
}

func TestRelative(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Second: "in 30 s", -5 * time.Minute: "5 min ago", 2*time.Hour + 5*time.Minute: "in 2 h 5 min",
		3 * time.Hour: "in 3 h", 72 * time.Hour: "in 3 days",
	} {
		if got := relative(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
	if gnot(1500000) != "1.5" || gnot(1) != "0.000001" || gnot(2000000) != "2" {
		t.Error("gnot")
	}
}

func TestNotifyPage(t *testing.T) {
	pub, priv, _ := webpush.GenerateVAPID()
	v, _ := webpush.ParseVAPID(pub, priv)
	s := newServer(t, &fakeChain{}, nil, &Push{VAPID: v, Subject: "mailto:ops@example.org"})
	code, body, hdr := get(t, s.Handler(), "/notify")
	if code != 200 || !strings.Contains(body, `data-vapid="`+pub+`"`) || !strings.Contains(body, `data-target="`+escrow+`"`) ||
		!strings.Contains(body, `data-gnotif-server="https://gnotif.example/onyx"`) || !strings.Contains(body, `src="/static/notify.js"`) {
		t.Fatalf("%d\n%s", code, body)
	}
	if csp := hdr.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "connect-src 'self' https://gnotif.example") {
		t.Fatalf("csp %q", csp)
	}
	for path, want := range map[string]string{
		"/sw.js":                  "gnotif service worker",
		"/bp/sw.js":               "showNotification",
		"/static/gnotif-0.4.0.js": "var Gnotif",
		"/static/notify.js":       `from "/static/gnotif-0.4.0.js"`,
		"/static/style.css":       "--accent",
		"/static/mona-sans.woff2": "wOF2",
	} {
		code, body, hdr := get(t, s.Handler(), path)
		if code != 200 || !strings.Contains(body, want) || hdr.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: %d %v", path, code, hdr)
		}
	}
	if _, _, hdr := get(t, s.Handler(), "/static/mona-sans.woff2"); hdr.Get("Content-Type") != "font/woff2" {
		t.Errorf("font content type %q", hdr.Get("Content-Type"))
	}
}

// The vendored gnotif files are the npm gnotif@0.4.0 files (PROVENANCE).
func TestVendoredGnotif(t *testing.T) {
	for name, want := range map[string]string{
		"static/vendor/gnotif-0.4.0/gnotif.js": "5058c28d8c3c33a56c6ef6eb9ac9b1786e1fd81b51a6c5f5d28a36af45c284b8",
		"static/vendor/gnotif-0.4.0/sw.js":     "5f82bbb451f89283ce5b396013bc9e299b3699cef3b68e78498281a85f158e5c",
		"static/vendor/gnotif-0.4.0/LICENSE":   "cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30",
	} {
		bz, err := fs.ReadFile(staticFS, name)
		if err != nil {
			t.Fatal(err)
		}
		if sum := sha256.Sum256(bz); hex.EncodeToString(sum[:]) != want {
			t.Errorf("%s: sha256 %x", name, sum)
		}
	}
}

// browser is a push subscriber: its keys and the endpoint's received pushes.
type browser struct {
	priv *ecdh.PrivateKey
	auth []byte
	sub  webpush.Subscription

	mu     sync.Mutex
	got    []notification
	status int
}

func newBrowser(t *testing.T, srv *httptest.Server, path string) *browser {
	b := &browser{status: http.StatusCreated}
	b.priv, _ = ecdh.P256().GenerateKey(rand.Reader)
	b.auth = make([]byte, 16)
	rand.Read(b.auth)
	enc := base64.RawURLEncoding
	b.sub = webpush.Subscription{Endpoint: srv.URL + path, Keys: webpush.Keys{P256dh: enc.EncodeToString(b.priv.PublicKey().Bytes()), Auth: enc.EncodeToString(b.auth)}}
	return b
}

// received returns the approval pushes (not the verification push).
func (b *browser) received() []notification {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []notification
	for _, n := range b.got {
		if n.Link != "/notify" {
			out = append(out, n)
		}
	}
	return out
}

func (b *browser) verified() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.got) > 0 && b.got[0].Title == "Backup notifications are on" && b.got[0].Link == "/notify"
}

func (b *browser) setStatus(code int) {
	b.mu.Lock()
	b.status = code
	b.mu.Unlock()
}

// reroute sends every request to srv, keeping the path: endpoints on
// allowlisted push hosts reach a local push service.
type reroute struct{ srv *httptest.Server }

func (r reroute) RoundTrip(req *http.Request) (*http.Response, error) {
	u, _ := url.Parse(r.srv.URL)
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(req)
}

// unreachable is a push service nobody answers.
type unreachable struct{}

func (unreachable) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection refused")
}

// statusService answers every push with *code.
func statusService(code *int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(*code)
	}))
}

// pushService routes /push/<n> to browsers[n] and decrypts each message.
func pushService(t *testing.T, browsers map[string]*browser) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := browsers[r.URL.Path]
		if b == nil || !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		plain, err := webpush.Decrypt(b.priv, b.auth, body)
		if err != nil {
			t.Errorf("decrypt: %v", err)
		}
		var n notification
		json.Unmarshal(plain, &n)
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.status == http.StatusCreated {
			b.got = append(b.got, n)
		}
		w.WriteHeader(b.status)
	}))
}

func postJSON(t *testing.T, h http.Handler, path, origin, body string) int {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func subBody(addr string, sub webpush.Subscription) string {
	bz, _ := json.Marshal(map[string]any{"address": addr, "subscription": sub})
	return string(bz)
}

func testPush(t *testing.T, file string) *Push {
	pub, priv, _ := webpush.GenerateVAPID()
	v, _ := webpush.ParseVAPID(pub, priv)
	return &Push{VAPID: v, Subject: "mailto:ops@example.org", StoreFile: file, MaxPerAddress: 2, MaxSubscriptions: 3}
}

func TestSubscribeChecks(t *testing.T) {
	ps := pushService(t, nil)
	defer ps.Close()
	b := newBrowser(t, ps, "/push/0")
	created := http.StatusOK
	accept := statusService(&created)
	defer accept.Close()
	p := testPush(t, "")
	p.Client = &http.Client{Transport: reroute{accept}}
	s := newServer(t, &fakeChain{}, nil, p)
	h := s.Handler()
	const o = "https://bridge.example"
	fcm := b.sub
	fcm.Endpoint = "https://fcm.googleapis.com/fcm/send/abc"
	if c := postJSON(t, h, "/bp/subscribe", o, subBody(owner, fcm)); c != http.StatusNoContent {
		t.Fatalf("fcm endpoint: %d", c)
	}
	win := fcm
	win.Endpoint = "https://db5p.notify.windows.com/w/?token=x"
	if c := postJSON(t, h, "/bp/subscribe", o, subBody(approver, win)); c != http.StatusNoContent {
		t.Fatalf("wns endpoint: %d", c)
	}
	for name, tc := range map[string]struct {
		origin, body string
		want         int
	}{
		"other origin":   {"https://evil.example", subBody(owner, fcm), http.StatusForbidden},
		"no origin":      {"", subBody(owner, fcm), http.StatusForbidden},
		"bad address":    {o, subBody("g1nope", fcm), http.StatusBadRequest},
		"local endpoint": {o, subBody(owner, b.sub), http.StatusBadRequest},
		"unknown host":   {o, subBody(owner, webpush.Subscription{Endpoint: "https://evil.example/x", Keys: fcm.Keys}), http.StatusBadRequest},
		"suffix trick":   {o, subBody(owner, webpush.Subscription{Endpoint: "https://evilnotify.windows.com/x", Keys: fcm.Keys}), http.StatusBadRequest},
		"port":           {o, subBody(owner, webpush.Subscription{Endpoint: "https://fcm.googleapis.com:8443/x", Keys: fcm.Keys}), http.StatusBadRequest},
		"bad keys":       {o, subBody(owner, webpush.Subscription{Endpoint: "https://fcm.googleapis.com/x", Keys: webpush.Keys{P256dh: "AAAA", Auth: "AAAA"}}), http.StatusBadRequest},
		"too large":      {o, `{"address":"` + strings.Repeat("a", 5000) + `"}`, http.StatusBadRequest},
		"not json":       {o, "address=g1", http.StatusBadRequest},
	} {
		if c := postJSON(t, h, "/bp/subscribe", tc.origin, tc.body); c != tc.want {
			t.Errorf("%s: %d, want %d", name, c, tc.want)
		}
	}
	req := httptest.NewRequest("POST", "/bp/subscribe", strings.NewReader(subBody(owner, fcm)))
	req.Header.Set("Origin", o)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("form post: %d", rec.Code)
	}
	req = httptest.NewRequest("POST", "/bp/subscribe", strings.NewReader(subBody(owner, fcm)))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Errorf("same-origin fetch without Origin: %d", rec.Code)
	}
	if n := len(s.store.forAddresses(now, owner, approver)); n != 2 {
		t.Fatalf("store has %d", n)
	}
	// Per-address cap (2) and store cap (3) refuse new endpoints; replacing
	// an endpoint's record is always allowed.
	sub := func(ep, addr string) int {
		x := fcm
		x.Endpoint = "https://fcm.googleapis.com/fcm/send/" + ep
		return postJSON(t, h, "/bp/subscribe", o, subBody(addr, x))
	}
	if c := sub("o2", owner); c != http.StatusNoContent {
		t.Fatalf("2nd owner endpoint: %d", c)
	}
	if c := sub("o3", agentKey); c != http.StatusTooManyRequests {
		t.Fatalf("store cap: %d", c)
	}
	if c := sub("abc", owner); c != http.StatusNoContent {
		t.Fatalf("replace: %d", c)
	}
	if c := postJSON(t, h, "/bp/unsubscribe", o, `{"endpoint":"https://fcm.googleapis.com/fcm/send/o2"}`); c != http.StatusNoContent {
		t.Fatalf("unsubscribe: %d", c)
	}
	if c := postJSON(t, h, "/bp/unsubscribe", "https://evil.example", `{"endpoint":"https://fcm.googleapis.com/fcm/send/abc"}`); c != http.StatusForbidden {
		t.Fatalf("cross-origin unsubscribe: %d", c)
	}
	if n := len(s.store.forAddresses(now, owner)); n != 1 {
		t.Fatalf("owner has %d after unsubscribe", n)
	}
	if c := sub("o3", owner); c != http.StatusNoContent {
		t.Fatalf("after unsubscribe: %d", c)
	}
	if c := sub("o4", owner); c != http.StatusTooManyRequests {
		t.Fatalf("per-address cap: %d", c)
	}
}

func TestRateLimitPerIP(t *testing.T) {
	s, err := New(&fakeChain{}, nil, Config{BaseURL: "https://b.example", Escrow: escrow, Gnoweb: "https://g.example",
		RateLimit: RateLimit{PerSecond: 0.001, Burst: 2}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	codes := func(ip string) (out []int) {
		for range 3 {
			req := httptest.NewRequest("GET", "/a/1/1.x.1", nil)
			req.RemoteAddr = ip + ":1234"
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			out = append(out, rec.Code)
		}
		return out
	}
	if c := codes("10.0.0.1"); c[0] != 404 || c[1] != 404 || c[2] != 429 {
		t.Fatalf("ip 1: %v", c)
	}
	if c := codes("10.0.0.2"); c[0] != 404 {
		t.Fatalf("ip 2: %v", c)
	}
}

func TestStorePersists(t *testing.T) {
	f := filepath.Join(t.TempDir(), "push.json")
	st, err := openStore(f, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	r := record{Address: owner, Sub: webpush.Subscription{Endpoint: "https://fcm.googleapis.com/x"}, Created: now, Expires: now.Add(time.Hour)}
	if err := st.put(r, now); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file %v %v", fi, err)
	}
	st2, err := openStore(f, 10, 2)
	if err != nil || len(st2.forAddresses(now, owner)) != 1 || st2.addressCounts[owner] != 1 {
		t.Fatalf("reopen: %v %+v", err, st2)
	}
	if ok, err := st2.removeIf(r.Sub.Endpoint, approver); ok || err != nil {
		t.Fatal("removeIf removed another address's record")
	}
	st2.remove(r.Sub.Endpoint)
	st3, _ := openStore(f, 10, 2)
	if len(st3.byEndpoint) != 0 {
		t.Fatal("remove not persisted")
	}
}

type fakeFeed struct {
	ch    chan events.Event
	pkg   string
	types []string

	mu      sync.Mutex
	history []events.Event
	ranges  [][2]int64
	indexed int64
}

func (f *fakeFeed) IndexedHeight(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.indexed, nil
}

func (f *fakeFeed) History(_ context.Context, pkg string, types []string, from, to int64) ([]events.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ranges = append(f.ranges, [2]int64{from, to})
	var out []events.Event
	for _, e := range f.history {
		if e.PkgPath == pkg && e.Height >= from && e.Height <= to && slices.Contains(types, e.Type) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *fakeFeed) Subscribe(ctx context.Context, pkg string, types []string) (<-chan events.Event, error) {
	f.pkg, f.types = pkg, types
	out := make(chan events.Event)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-f.ch:
				out <- ev
			}
		}
	}()
	return out, nil
}

func TestBackupPushOnApprovalRequested(t *testing.T) {
	browsers := map[string]*browser{}
	ps := pushService(t, browsers)
	defer ps.Close()
	ownerB, apprB, otherB, goneB, badB := newBrowser(t, ps, "/push/owner"), newBrowser(t, ps, "/push/appr"), newBrowser(t, ps, "/push/other"), newBrowser(t, ps, "/push/gone"), newBrowser(t, ps, "/push/bad")
	for _, b := range []*browser{ownerB, apprB, otherB, goneB, badB} {
		browsers[strings.TrimPrefix(b.sub.Endpoint, ps.URL)] = b
	}
	p := testPush(t, filepath.Join(t.TempDir(), "push.json"))
	p.AllowInsecureEndpoints, p.MaxSubscriptions, p.MaxPerAddress = true, 10, 5
	feed := &fakeFeed{ch: make(chan events.Event)}
	s := newServer(t, &fakeChain{}, feed, p)
	h := s.Handler()
	for addr, b := range map[string]*browser{owner: ownerB, approver: apprB, agentKey: otherB} {
		if c := postJSON(t, h, "/bp/subscribe", "https://bridge.example", subBody(addr, b.sub)); c != http.StatusNoContent {
			t.Fatalf("subscribe %s: %d", addr, c)
		}
	}
	for _, b := range []*browser{goneB, badB} {
		if c := postJSON(t, h, "/bp/subscribe", "https://bridge.example", subBody(owner, b.sub)); c != http.StatusNoContent {
			t.Fatal(c)
		}
	}
	for _, b := range []*browser{ownerB, apprB, otherB, goneB, badB} {
		if !b.verified() {
			t.Fatalf("%s: no verification push", b.sub.Endpoint)
		}
	}
	// The push service later forgets one subscription and refuses another.
	goneB.setStatus(http.StatusGone)
	badB.setStatus(http.StatusForbidden)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- s.Run(ctx) }()
	feed.ch <- events.Event{Type: "ApprovalRequested", PkgPath: escrow, Attrs: map[string]string{
		"task": "4.pay:x.12", "grant": "5", "amount": "2000000", "payee": "g1payee", "paymentId": "pay:x",
		"owner": owner, "approver": approver, "url": "/r/x:grant/5/approvals",
	}}
	want := notification{Title: "Approval needed", Body: "2000000 ugnot to g1payee (grant 5)", Link: "/a/5/4.pay:x.12"}
	deadline := time.Now().Add(5 * time.Second)
	for len(ownerB.received()) == 0 || len(apprB.received()) == 0 || len(s.store.forAddresses(now, owner)) != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("owner %v approver %v store %d", ownerB.received(), apprB.received(), len(s.store.forAddresses(now, owner)))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if g := ownerB.received(); len(g) != 1 || g[0] != want {
		t.Fatalf("owner got %+v", g)
	}
	if g := apprB.received(); len(g) != 1 || g[0] != want {
		t.Fatalf("approver got %+v", g)
	}
	if feed.pkg != escrow || len(feed.types) != 1 || feed.types[0] != "ApprovalRequested" {
		t.Fatalf("feed %s %v", feed.pkg, feed.types)
	}
	time.Sleep(100 * time.Millisecond)
	if len(otherB.received()) != 0 {
		t.Fatal("unrelated address got a push")
	}
	cancel()
	<-done
}

// The backup link (and so the notification tag) equals the link gnotif
// renders from the trigger "/a/{grant}/{task}": each attribute PathEscaped.
func TestNotificationLinkMatchesGnotif(t *testing.T) {
	n := approvalNotification(map[string]string{"grant": "1", "task": "1.pay/big?x#y.1", "amount": "2", "payee": "p"})
	if n.Link != "/a/1/1.pay%2Fbig%3Fx%23y.1" {
		t.Fatal(n.Link)
	}
}

// A subscription is stored only once its push service accepted a
// verification push encrypted to its keys.
func TestSubscribeVerifies(t *testing.T) {
	browsers := map[string]*browser{}
	ps := pushService(t, browsers)
	defer ps.Close()
	ok, refused := newBrowser(t, ps, "/push/ok"), newBrowser(t, ps, "/push/refused")
	browsers["/push/ok"], browsers["/push/refused"] = ok, refused
	refused.status = http.StatusBadRequest
	p := testPush(t, "")
	p.Client = &http.Client{Transport: reroute{ps}}
	s := newServer(t, &fakeChain{}, nil, p)
	h := s.Handler()
	on := func(b *browser) webpush.Subscription {
		x := b.sub
		x.Endpoint = "https://fcm.googleapis.com" + strings.TrimPrefix(b.sub.Endpoint, ps.URL)
		return x
	}
	if c := postJSON(t, h, "/bp/subscribe", "https://bridge.example", subBody(owner, on(ok))); c != http.StatusNoContent || !ok.verified() {
		t.Fatalf("accepted: %d", c)
	}
	if c := postJSON(t, h, "/bp/subscribe", "https://bridge.example", subBody(owner, on(refused))); c != http.StatusBadRequest {
		t.Fatalf("refused by push service: %d", c)
	}
	// A made-up subscription whose push service never answers.
	fake := on(ok)
	fake.Endpoint = "https://fcm.googleapis.com/fcm/send/made-up"
	p.Client.Transport = unreachable{}
	if c := postJSON(t, h, "/bp/subscribe", "https://bridge.example", subBody(owner, fake)); c != http.StatusBadRequest {
		t.Fatalf("unreachable: %d", c)
	}
	if recs := s.store.forAddresses(now, owner); len(recs) != 1 || recs[0].Sub.Endpoint != on(ok).Endpoint || !recs[0].Expires.Equal(now.Add(60*24*time.Hour)) {
		t.Fatalf("store %+v", recs)
	}
}

// Records lapse at their TTL: they get no pushes and free their slots.
func TestStoreTTL(t *testing.T) {
	st, _ := openStore("", 2, 1)
	rec := func(ep, addr string, exp time.Time) record {
		return record{Address: addr, Sub: webpush.Subscription{Endpoint: ep}, Created: now, Expires: exp}
	}
	if err := st.put(rec("a", owner, now.Add(time.Hour)), now); err != nil {
		t.Fatal(err)
	}
	if err := st.put(rec("b", approver, now.Add(time.Hour)), now); err != nil {
		t.Fatal(err)
	}
	if err := st.put(rec("c", agentKey, now.Add(2*time.Hour)), now); !errors.Is(err, errFull) {
		t.Fatalf("full store: %v", err)
	}
	later := now.Add(time.Hour)
	if n := len(st.forAddresses(later, owner, approver)); n != 0 {
		t.Fatalf("expired records still pushed: %d", n)
	}
	if err := st.put(rec("c", owner, later.Add(time.Hour)), later); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if len(st.byEndpoint) != 1 || st.addressCounts[owner] != 1 || st.addressCounts[approver] != 0 {
		t.Fatalf("not pruned: %+v %+v", st.byEndpoint, st.addressCounts)
	}
}

func TestRefreshBeforeDeadline(t *testing.T) {
	const id = "1.pay-1.7"
	c := &fakeChain{tasks: map[string]string{id: task(id, "1", "TASK_STATE_INPUT_REQUIRED", "", "g1payee", 5, now.Add(12*time.Second).Unix())}}
	_, body, _ := get(t, newServer(t, c, nil, nil).Handler(), "/a/1/"+id)
	if !strings.Contains(body, `<meta http-equiv="refresh" content="8">`) || !strings.Contains(body, "func=Approve") {
		t.Fatalf("body\n%s", body)
	}
}

func TestLimitKeyIPv6Prefix(t *testing.T) {
	if a, b := limitKey("2001:db8:1:2:aaaa::1"), limitKey("2001:db8:1:2:bbbb::9"); a != b || a != "2001:db8:1:2::/64" {
		t.Fatalf("%s %s", a, b)
	}
	if limitKey("2001:db8:1:3::1") == limitKey("2001:db8:1:2::1") || limitKey("10.0.0.1") != "10.0.0.1" {
		t.Fatal("distinct prefixes share a bucket")
	}
}

// With the web app, a pending request's page opens it in the app; the
// gnoweb links stay.
func TestApprovalPageAppLink(t *testing.T) {
	const id = "1.pay-1.7"
	grants := map[string]string{"1": `{"id":1,"owner":"` + owner + `","agent":"` + agentKey + `","approver":"` + approver + `","root":1}`}
	for _, tc := range []struct {
		state string
		link  bool
	}{{"TASK_STATE_INPUT_REQUIRED", true}, {"TASK_STATE_COMPLETED", false}} {
		c := &fakeChain{tasks: map[string]string{id: task(id, "1", tc.state, "", "g1payee", 1500000, now.Add(time.Hour).Unix())}, grants: grants}
		s, err := New(c, nil, Config{
			BaseURL: "https://bridge.example", Escrow: escrow, Gnoweb: "https://gnoweb.example",
			App: &App{RPCPublic: "http://127.0.0.1:26657"}, Now: func() time.Time { return now },
		})
		if err != nil {
			t.Fatal(err)
		}
		_, body, _ := get(t, s.Handler(), "/a/1/"+id)
		app := strings.Contains(body, `<a class="btn btn-approve" href="/app/approvals/1.pay-1.7">Open in Behalf</a>`)
		if app != tc.link || strings.Contains(body, "func=Approve") != tc.link {
			t.Fatalf("%s: app link %v\n%s", tc.state, app, body)
		}
	}
}
