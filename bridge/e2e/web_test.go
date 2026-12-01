//go:build e2e

package e2e

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gnolang/gno/tm2/pkg/sdk/bank"
	"github.com/gnolang/gno/tm2/pkg/std"
	"github.com/gorilla/websocket"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
	"behalf/bridge/internal/web"
	"behalf/bridge/internal/webpush"
)

const gnoweb = "http://127.0.0.1:8888"

type pages struct {
	srv *web.Server
	url string
}

// startPages serves the web pages in-process against the local stack; with
// push set it also follows ApprovalRequested from the current height.
func startPages(t *testing.T, ctx context.Context, e env, push *web.Push, gnotifServer string) *pages {
	t.Helper()
	head, err := e.c.Height(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f, err := events.New(events.Config{
		IndexerWS: e.indexer, Blocks: events.RPCBlocks{RPC: e.c.RPC()}, FromHeight: head,
		PollInterval: 300 * time.Millisecond, RetryInterval: 2 * time.Second, StallTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewUnstartedServer(nil)
	base := "http://" + hs.Listener.Addr().String()
	s, err := web.New(e.c, f, web.Config{
		BaseURL: base, Escrow: behalf, Gnoweb: gnoweb, Push: push,
		Gnotif:    web.Gnotif{Server: gnotifServer},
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

func (p *pages) get(t *testing.T, path string) (int, string) {
	t.Helper()
	resp, err := http.Get(p.url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	bz, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(bz)
}

// funded is a fresh plain key holding 10 GNOT, so it can sign its own txs.
func funded(t *testing.T, ctx context.Context, e env) chain.Signer {
	t.Helper()
	k := freshKey(t)
	amt, _ := std.ParseCoins("10000000ugnot")
	if _, _, err := e.c.Broadcast(ctx, e.test1, chain.TxOpts{}, bank.MsgSend{FromAddress: e.test1.Caller(), ToAddress: k.Caller(), Amount: amt}); err != nil {
		t.Fatalf("fund: %v", err)
	}
	return k
}

type approvalSetup struct {
	gid, payee string
	agent      string // the session key's address
	sess       chain.Signer
	approver   chain.Signer
	owner      chain.Signer
}

// approvalGrant opens a grant (owner a fresh master) whose agent is a session
// key of the owner and whose approver is a fresh funded key; payments above 1 GNOT need
// approval.
func approvalGrant(t *testing.T, ctx context.Context, e env) approvalSetup {
	t.Helper()
	key := freshKey(t)
	owner := master(t, ctx, e)
	sess := newSession(t, ctx, e.c, owner, key)
	appr := funded(t, ctx, e)
	payee := freshKey(t).Key().String()
	gid, _, err := e.c.CallWith(ctx, owner, chain.TxOpts{Send: "5000000ugnot"}, behalf, "OpenGrant",
		key.Key().String(), "session", "budget=5000000;max=2000000;approve_above=1000000;payees="+payee,
		appr.Caller().String(), strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10))
	if err != nil {
		t.Fatal(err)
	}
	return approvalSetup{gid: gid, payee: payee, agent: key.Key().String(), sess: sess, approver: appr, owner: owner}
}

// request makes an over-threshold Authorize and returns its approval task id.
func (a approvalSetup) request(t *testing.T, ctx context.Context, e env, deadline time.Time) string {
	t.Helper()
	pid := token("big")
	r, _, err := e.c.Call(ctx, a.sess, behalf, "Authorize", a.gid, a.payee, "1500000", pid, strconv.FormatInt(deadline.Unix(), 10), "")
	id, ok := strings.CutPrefix(r, "needs_approval:")
	if err != nil || !ok || !strings.HasPrefix(id, a.gid+"."+pid+".") {
		t.Fatalf("Authorize %q, %v", r, err)
	}
	return id
}

func signable(body string) bool {
	return strings.Contains(body, "func=Approve") || strings.Contains(body, "func=Reject") || strings.Contains(body, "-func Approve")
}

// Over-threshold Authorize → /a/ page pending with the gnoweb links →
// the approver approves on chain → the page shows approved; Reject likewise.
func TestApprovalPageApproveReject(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 2*time.Minute)
	p := startPages(t, ctx, e, nil, "")
	a := approvalGrant(t, ctx, e)
	id := a.request(t, ctx, e, time.Now().Add(time.Hour))
	path := "/a/" + a.gid + "/" + id

	code, body := p.get(t, path)
	esc := url.QueryEscape(id)
	for _, want := range []string{
		"Waiting for approval", "1.5 <span>GNOT</span>", a.payee, a.approver.Caller().String(), a.agent,
		`href="` + gnoweb + `/r/` + ns + `/behalf/v0$help&amp;func=Approve&amp;taskID=` + esc + `"`,
		`href="` + gnoweb + `/r/` + ns + `/behalf/v0$help&amp;func=Reject&amp;taskID=` + esc + `"`,
	} {
		if code != 200 || !strings.Contains(body, want) {
			t.Fatalf("pending page %d missing %q\n%s", code, want, body)
		}
	}
	// The link gnoweb renders is the one the realm's own approvals page uses.
	if r, err := e.c.Render(ctx, behalf, "grant/"+a.gid+"/approvals"); err != nil || !strings.Contains(r, "$help&func=Approve&taskID="+esc) {
		t.Fatalf("realm approvals page: %v\n%s", err, r)
	}
	if code, body := p.get(t, "/a/"+a.gid+"/"+id[:strings.LastIndexByte(id, '.')]+".999999"); code != 404 || signable(body) {
		t.Fatalf("stale seq: %d", code)
	}
	if code, body := p.get(t, "/a/999999/"+id); code != 404 || signable(body) {
		t.Fatalf("wrong grant: %d", code)
	}

	if r, _, err := e.c.Call(ctx, a.approver, behalf, "Approve", id); err != nil || r != "ok" {
		t.Fatalf("Approve %q, %v", r, err)
	}
	code, body = p.get(t, path)
	if code != 200 || !strings.Contains(body, "Approved") || signable(body) {
		t.Fatalf("approved page %d\n%s", code, body)
	}

	id2 := a.request(t, ctx, e, time.Now().Add(time.Hour))
	if r, _, err := e.c.Call(ctx, a.approver, behalf, "Reject", id2); err != nil || r != "ok" {
		t.Fatalf("Reject %q, %v", r, err)
	}
	code, body = p.get(t, "/a/"+a.gid+"/"+id2)
	if code != 200 || !strings.Contains(body, "Rejected") || signable(body) {
		t.Fatalf("rejected page %d\n%s", code, body)
	}
}

// Review focus #4: a request past its deadline shows expired with nothing
// to sign, before and after the chain records the expiry.
func TestApprovalPageExpired(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 2*time.Minute)
	p := startPages(t, ctx, e, nil, "")
	a := approvalGrant(t, ctx, e)
	id := a.request(t, ctx, e, time.Now().Add(10*time.Second))
	path := "/a/" + a.gid + "/" + id
	if _, body := p.get(t, path); !strings.Contains(body, "Waiting for approval") {
		t.Fatalf("not pending at first\n%s", body)
	}
	time.Sleep(11 * time.Second)
	code, body := p.get(t, path)
	if code != 200 || !strings.Contains(body, "Expired") || signable(body) {
		t.Fatalf("expired (chain still pending) %d\n%s", code, body)
	}
	// An Approve after the deadline only records the expiry on chain.
	if r, _, err := e.c.Call(ctx, a.approver, behalf, "Approve", id); err != nil || r != "expired" {
		t.Fatalf("late Approve %q, %v", r, err)
	}
	if st, _ := e.c.QEvalCall(ctx, behalf, "GetTaskStatus", id); !strings.Contains(st, `"TASK_STATE_CANCELED"`) {
		t.Fatalf("chain %s", st)
	}
	code, body = p.get(t, path)
	if code != 200 || !strings.Contains(body, "Expired") || signable(body) {
		t.Fatalf("expired (on chain) %d\n%s", code, body)
	}
	if code, body := p.get(t, "/a/"+a.gid+"/"+a.gid+".never-requested.1"); code != 404 || signable(body) {
		t.Fatalf("unknown id: %d", code)
	}
}

// pushBrowser is a subscription whose endpoint is a local receiver that
// decrypts each push.
type pushBrowser struct {
	priv *ecdh.PrivateKey
	auth []byte
	sub  webpush.Subscription

	mu  sync.Mutex
	got []map[string]string
}

func newPushReceiver(t *testing.T) (*httptest.Server, func() *pushBrowser) {
	var mu sync.Mutex
	byPath := map[string]*pushBrowser{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		b := byPath[r.URL.Path]
		mu.Unlock()
		if b == nil || !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") || r.Header.Get("Content-Encoding") != "aes128gcm" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		plain, err := webpush.Decrypt(b.priv, b.auth, body)
		if err != nil {
			t.Errorf("decrypt: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var n map[string]string
		json.Unmarshal(plain, &n)
		b.mu.Lock()
		b.got = append(b.got, n)
		b.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(srv.Close)
	n := 0
	return srv, func() *pushBrowser {
		b := &pushBrowser{auth: make([]byte, 16)}
		b.priv, _ = ecdh.P256().GenerateKey(rand.Reader)
		rand.Read(b.auth)
		mu.Lock()
		n++
		path := "/push/" + strconv.Itoa(n)
		byPath[path] = b
		mu.Unlock()
		enc := base64.RawURLEncoding
		b.sub = webpush.Subscription{Endpoint: srv.URL + path, Keys: webpush.Keys{P256dh: enc.EncodeToString(b.priv.PublicKey().Bytes()), Auth: enc.EncodeToString(b.auth)}}
		return b
	}
}

// received returns the approval pushes; the first push of every
// subscription is the bridge's verification push.
func (b *pushBrowser) received() []map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.got) == 0 || b.got[0]["link"] != "/notify" {
		panic("no verification push before the approval pushes")
	}
	return append([]map[string]string(nil), b.got[1:]...)
}

func (p *pages) subscribe(t *testing.T, addr string, sub webpush.Subscription) {
	t.Helper()
	bz, _ := json.Marshal(map[string]any{"address": addr, "subscription": sub})
	req, _ := http.NewRequest("POST", p.url+"/bp/subscribe", strings.NewReader(string(bz)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", p.url)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("subscribe %s: %d", addr, resp.StatusCode)
	}
}

// Backup push: subscriptions for the owner and the approver each get one
// push on ApprovalRequested, linking to the /a/ page; others get none.
func TestBackupPushOnApprovalRequested(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 2*time.Minute)
	_, newBrowser := newPushReceiver(t)
	pub, priv, _ := webpush.GenerateVAPID()
	v, _ := webpush.ParseVAPID(pub, priv)
	push := &web.Push{VAPID: v, Subject: "mailto:ops@example.org", StoreFile: filepath.Join(t.TempDir(), "push.json"), AllowInsecureEndpoints: true}
	p := startPages(t, ctx, e, push, "")
	a := approvalGrant(t, ctx, e)
	ownerB, apprB, otherB := newBrowser(), newBrowser(), newBrowser()
	p.subscribe(t, a.owner.Caller().String(), ownerB.sub)
	p.subscribe(t, a.approver.Caller().String(), apprB.sub)
	p.subscribe(t, freshKey(t).Caller().String(), otherB.sub)

	id := a.request(t, ctx, e, time.Now().Add(time.Hour))
	link := "/a/" + a.gid + "/" + url.PathEscape(id)
	waitFor(t, 20*time.Second, "backup pushes", func() bool { return len(ownerB.received()) > 0 && len(apprB.received()) > 0 })
	time.Sleep(time.Second)
	want := map[string]string{"title": "Approval needed", "body": "1500000 ugnot to " + a.payee + " (grant " + a.gid + ")", "link": link}
	for name, b := range map[string]*pushBrowser{"owner": ownerB, "approver": apprB} {
		if g := b.received(); len(g) != 1 || fmt.Sprint(g[0]) != fmt.Sprint(want) {
			t.Fatalf("%s got %v, want %v", name, g, want)
		}
	}
	if g := otherB.received(); len(g) != 0 {
		t.Fatalf("unrelated subscriber got %v", g)
	}
	if code, body := p.get(t, link); code != 200 || !strings.Contains(body, "Waiting for approval") || !signable(body) {
		t.Fatalf("linked page %d\n%s", code, body)
	}
}

// gnotif end to end (best effort): a local gnotifd on the stack's indexer
// matches r/behalf's declared triggers for the owner and the approver, and
// its link is the backup push's link and opens the pending /a/ page.
func TestGnotifLinkOpensApprovalPage(t *testing.T) {
	e := setup(t)
	bin := os.Getenv("BEHALF_GNOTIFD")
	if bin == "" {
		t.Skip("BEHALF_GNOTIFD unset (make gnotifd)")
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("gnotifd: %v", err)
	}
	ctx := ctxT(t, 2*time.Minute)
	gn := startGnotifd(t, bin, strings.Replace(strings.Replace(e.indexer, "ws://", "http://", 1), "wss://", "https://", 1))

	var triggers []struct {
		ID, Event, Param, Link string
		Verified               bool
	}
	waitFor(t, 30*time.Second, "gnotifd triggers", func() bool {
		resp, err := http.Get(gn + "/v1/triggers?target=" + url.QueryEscape(behalf))
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		triggers = nil
		return json.NewDecoder(resp.Body).Decode(&triggers) == nil && len(triggers) == 2
	})
	byParam := map[string]string{}
	for _, tr := range triggers {
		if tr.Event != "ApprovalRequested" || !tr.Verified || tr.Link != "/a/{grant}/{task}" {
			t.Fatalf("trigger %+v", tr)
		}
		byParam[tr.Param] = tr.ID
	}
	p := startPages(t, ctx, e, nil, gn)
	a := approvalGrant(t, ctx, e)
	appr := a.approver.Caller().String()

	ws, _, err := websocket.DefaultDialer.DialContext(ctx, strings.Replace(gn, "http://", "ws://", 1)+"/v1/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	optins := map[string]any{"type": "optins", "optins": []map[string]string{
		{"trigger": byParam["owner"], "value": a.owner.Caller().String()},
		{"trigger": byParam["approver"], "value": appr},
	}}
	if err := ws.WriteJSON(optins); err != nil {
		t.Fatal(err)
	}
	var ack map[string]any
	if err := ws.ReadJSON(&ack); err != nil || ack["type"] != "optins" {
		t.Fatalf("optins ack %v, %v", ack, err)
	}
	id := a.request(t, ctx, e, time.Now().Add(time.Hour))
	got := map[string]string{} // trigger -> link
	ws.SetReadDeadline(time.Now().Add(30 * time.Second))
	for len(got) < 2 {
		var f struct{ Type, Trigger, Value, Title, Body, Link string }
		if err := ws.ReadJSON(&f); err != nil {
			t.Fatalf("gnotif frames %v: %v", got, err)
		}
		if f.Type == "notification" {
			got[f.Trigger] = f.Link
		}
	}
	link := "/a/" + a.gid + "/" + url.PathEscape(id)
	if got[byParam["owner"]] != link || got[byParam["approver"]] != link {
		t.Fatalf("gnotif links %v, want %s", got, link)
	}
	if code, body := p.get(t, link); code != 200 || !strings.Contains(body, "Waiting for approval") || !signable(body) {
		t.Fatalf("gnotif link page %d\n%s", code, body)
	}
	if code, body := p.get(t, "/notify"); code != 200 || !strings.Contains(body, `data-gnotif-server="`+gn+`"`) {
		t.Fatalf("notify page %d", code)
	}
}

// startGnotifd runs gnotifd on the stack's indexer, following the vendored
// registry from height 1, with live connections on.
func startGnotifd(t *testing.T, bin, indexer string) string {
	t.Helper()
	keys, err := exec.Command(bin, "keygen").Output()
	if err != nil {
		t.Fatalf("gnotifd keygen: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	dir := t.TempDir()
	cmd := exec.Command(bin, "-indexer", indexer, "-registry", "gno.land/r/nym-gfanton001/gnotif/v1",
		"-start-height", "1", "-vapid-subject", "mailto:ops@example.org", "-listen", addr,
		"-db", filepath.Join(dir, "gnotif.db"), "-poll", "500ms", "-stream-max", "10")
	cmd.Env = append(os.Environ(), strings.Fields(string(keys))...)
	logf, _ := os.Create(filepath.Join(dir, "gnotifd.log"))
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(os.Interrupt)
		cmd.Wait()
		logf.Close()
		if t.Failed() {
			bz, _ := os.ReadFile(logf.Name())
			t.Logf("gnotifd log:\n%s", bz)
		}
	})
	base := "http://" + addr
	waitFor(t, 15*time.Second, "gnotifd", func() bool {
		resp, err := http.Get(base + "/v1/")
		if err == nil {
			resp.Body.Close()
		}
		return err == nil && resp.StatusCode == 200
	})
	return base
}
