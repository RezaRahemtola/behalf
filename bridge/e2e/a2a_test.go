//go:build e2e

package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"behalf/bridge/internal/a2a"
	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
	"behalf/bridge/internal/infer"
)

const (
	names     = "gno.land/r/" + ns + "/agents/names/v0"
	inference = "gno.land/r/" + ns + "/agents/inference/v0"
)

// lossyChain loses the broadcast result of the next lose SubmitTask txs:
// each is sent with too little gas to run, so CheckTx accepts it and
// DeliverTx fails, and the caller only learns the hash.
type lossyChain struct {
	*chain.Client
	lose atomic.Int32
}

func (l *lossyChain) CallWith(ctx context.Context, s chain.Signer, o chain.TxOpts, pkg, fn string, args ...string) (string, string, error) {
	if fn != "SubmitTask" || l.lose.Add(-1) < 0 {
		return l.Client.CallWith(ctx, s, o, pkg, fn, args...)
	}
	o.GasWanted = 1_000_000
	_, hash, err := l.Client.CallWith(ctx, s, o, pkg, fn, args...)
	var txErr *chain.TxError
	if !errors.As(err, &txErr) || txErr.Phase != "deliver" {
		return "", hash, fmt.Errorf("lossyChain: want a deliver failure, got %v", err)
	}
	return "", hash, &chain.UnknownError{Hash: hash, Err: errors.New("injected: connection reset")}
}

type bridge struct {
	srv  *a2a.Server
	url  string
	stop func()
}

func bearerToken(name string) string { return name + "-e2e-token-0123456789" }

// one is a single client, "agent", signing with s.
func one(s chain.Signer) map[string]chain.Signer { return map[string]chain.Signer{"agent": s} }

// startBridge serves the given agents in-process against the local stack,
// for the given clients (bearer token: bearerToken(name)).
func startBridge(t *testing.T, e env, c a2a.Chain, clients map[string]chain.Signer, agents ...a2a.AgentConfig) *bridge {
	t.Helper()
	f, err := events.New(events.Config{
		IndexerWS: e.indexer, Blocks: events.RPCBlocks{RPC: e.c.RPC()},
		PollInterval: 300 * time.Millisecond, RetryInterval: 2 * time.Second, StallTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cc []a2a.ClientConfig
	for name, s := range clients {
		cc = append(cc, a2a.ClientConfig{Name: name, TokenHash: sha256.Sum256([]byte(bearerToken(name))), Signer: s, Managed: s.Key().IsZero()})
	}
	hs := httptest.NewUnstartedServer(nil)
	base := "http://" + hs.Listener.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	srv, err := a2a.New(ctx, c, f, a2a.Config{
		BaseURL: base, ChainID: "dev", Escrow: behalf, Default: agents[0].Name, Agents: agents, Clients: cc,
		PollInterval: 500 * time.Millisecond, ResolveTimeout: 30 * time.Second, AllowPrivatePush: true,
		Backlog: f, ApprovalsLookback: 2000,
		Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	if err != nil {
		t.Fatal(err)
	}
	hs.Config.Handler = srv.Handler()
	hs.Start()
	done := make(chan struct{})
	go func() { srv.Run(ctx); close(done) }()
	var once sync.Once
	stop := func() { once.Do(func() { cancel(); <-done; hs.Close() }) }
	t.Cleanup(stop)
	return &bridge{srv: srv, url: base, stop: stop}
}

// bearer adds a token to every request.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// client is a stock a2a-go client of client "agent", knowing only the
// agent's card URL and its token.
func (b *bridge) client(t *testing.T, agent string, tr sdk.TransportProtocol) *a2aclient.Client {
	return b.clientAs(t, "agent", agent, tr)
}

func (b *bridge) clientAs(t *testing.T, name, agent string, tr sdk.TransportProtocol) *a2aclient.Client {
	t.Helper()
	ctx := context.Background()
	card, err := agentcard.DefaultResolver.Resolve(ctx, b.url+"/agents/"+agent+"/.well-known/agent-card.json")
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{Transport: bearer{bearerToken(name)}}
	c, err := a2aclient.NewFromCard(ctx, card, a2aclient.WithJSONRPCTransport(hc), a2aclient.WithRESTTransport(hc),
		a2aclient.WithConfig(a2aclient.Config{PreferredTransports: []sdk.TransportProtocol{tr}}))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func sendText(t *testing.T, ctx context.Context, c *a2aclient.Client, text string) *sdk.Task {
	t.Helper()
	res, err := c.SendMessage(ctx, &sdk.SendMessageRequest{Message: sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart(text))})
	if err != nil {
		t.Fatal(err)
	}
	task, ok := res.(*sdk.Task)
	if !ok {
		t.Fatalf("result %T", res)
	}
	return task
}

func gnoMeta(t *sdk.Task) map[string]any {
	g, _ := t.Metadata["gno"].(map[string]any)
	return g
}

func realmAgent(name, realm string) a2a.AgentConfig {
	return a2a.AgentConfig{Name: name, Realm: realm, Kind: a2a.KindRealm}
}

func TestA2AEchoCompleted(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 2*time.Minute)
	key := freshKey(t)
	sess := newSession(t, ctx, e.c, master(t, ctx, e), key)
	b := startBridge(t, e, e.c, one(sess), realmAgent("echo", echo))
	for _, tr := range []sdk.TransportProtocol{sdk.TransportProtocolJSONRPC, sdk.TransportProtocolHTTPJSON} {
		c := b.client(t, "echo", tr)
		task := sendText(t, ctx, c, "hello "+string(tr))
		if task.Status.State != sdk.TaskStateCompleted || task.Artifacts[0].Parts[0].Text() != "hello "+string(tr) {
			t.Fatalf("%s: %+v", tr, task)
		}
		onChain, err := e.c.QEvalCall(ctx, echo, "GetTaskStatus", string(task.ID))
		if err != nil || !strings.Contains(onChain, `"TASK_STATE_COMPLETED"`) || !strings.Contains(onChain, `"client":"`+key.Key().String()+`"`) {
			t.Fatalf("%s: chain task %s, %v", tr, onChain, err)
		}
		if g := gnoMeta(task); g["client"] != key.Key().String() || len(g["history"].([]any)) != 3 {
			t.Fatalf("%s: metadata %v", tr, g)
		}
	}
	// Streaming, then an input-required task continued by a second message.
	c := b.client(t, "echo", sdk.TransportProtocolJSONRPC)
	var states []string
	for ev, err := range c.SendStreamingMessage(ctx, &sdk.SendMessageRequest{Message: sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart("streamed"))}) {
		if err != nil {
			t.Fatal(err)
		}
		switch v := ev.(type) {
		case *sdk.Task:
			states = append(states, string(v.Status.State))
		case *sdk.TaskStatusUpdateEvent:
			states = append(states, string(v.Status.State))
		case *sdk.TaskArtifactUpdateEvent:
			states = append(states, "artifact")
		}
	}
	if got := strings.Join(states, " "); got != "TASK_STATE_SUBMITTED TASK_STATE_WORKING artifact TASK_STATE_COMPLETED" {
		t.Fatalf("stream %s", got)
	}
	task := sendText(t, ctx, c, "input needed")
	if task.Status.State != sdk.TaskStateInputRequired {
		t.Fatalf("state %s", task.Status.State)
	}
	msg := sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart("here it is"))
	msg.TaskID = task.ID
	res, err := c.SendMessage(ctx, &sdk.SendMessageRequest{Message: msg})
	if err != nil {
		t.Fatal(err)
	}
	if done := res.(*sdk.Task); done.Status.State != sdk.TaskStateCompleted || done.Artifacts[0].Parts[0].Text() != "here it is" {
		t.Fatalf("continued %+v", done)
	}
}

// A task the client's key submits without the bridge, which never polls it,
// reaches the bridge through its TaskUpdated events.
func TestA2ARealmTaskFromEvents(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 2*time.Minute)
	m := master(t, ctx, e)
	b := startBridge(t, e, e.c, one(m), realmAgent("echo", echo))
	c := b.client(t, "echo", sdk.TransportProtocolJSONRPC)
	id := token("oob")
	if r, _, err := e.c.Call(ctx, m, echo, "SubmitTask", id, "echo", "", "input out of band"); err != nil || !strings.Contains(r, "TASK_STATE_INPUT_REQUIRED") {
		t.Fatalf("SubmitTask %q, %v", r, err)
	}
	waitFor(t, 20*time.Second, "event-imported task in ListTasks", func() bool {
		l, err := c.ListTasks(ctx, &sdk.ListTasksRequest{})
		if err != nil {
			return false
		}
		for _, task := range l.Tasks {
			if string(task.ID) == id && task.Status.State == sdk.TaskStateInputRequired {
				return true
			}
		}
		return false
	})
}

func TestA2ANamesLookup(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, time.Minute)
	b := startBridge(t, e, e.c, one(newSession(t, ctx, e.c, master(t, ctx, e), freshKey(t))), realmAgent("names", names))
	c := b.client(t, "names", sdk.TransportProtocolHTTPJSON)
	task := sendText(t, ctx, c, "lookup: test1")
	if task.Status.State != sdk.TaskStateCompleted || task.Artifacts[0].Parts[0].Text() != "test1 -> "+ns {
		t.Fatalf("lookup %+v", task)
	}
	if g := gnoMeta(task); g["skill"] != "lookup" {
		t.Fatalf("skill %v", g["skill"])
	}
	msg := sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart("nym-nobody777"))
	msg.Metadata = map[string]any{"skill": "available"}
	res, err := c.SendMessage(ctx, &sdk.SendMessageRequest{Message: msg})
	if err != nil {
		t.Fatal(err)
	}
	if av := res.(*sdk.Task); av.Status.State != sdk.TaskStateCompleted || av.Artifacts[0].Parts[0].Text() != "available" ||
		!strings.Contains(av.Status.Message.Parts[0].Text(), "func=Register") {
		t.Fatalf("available %+v", av)
	}
	if nf := sendText(t, ctx, c, "lookup: nobody-at-all"); nf.Status.State != sdk.TaskStateFailed {
		t.Fatalf("unknown name %s", nf.Status.State)
	}
}

// webhook records push notification bodies.
type webhook struct {
	mu     sync.Mutex
	bodies []string
	srv    *httptest.Server
}

func newWebhook(t *testing.T) *webhook {
	w := &webhook{}
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		bz, _ := io.ReadAll(r.Body)
		w.mu.Lock()
		w.bodies = append(w.bodies, string(bz))
		w.mu.Unlock()
	}))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *webhook) saw(s string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, b := range w.bodies {
		if strings.Contains(b, s) {
			return true
		}
	}
	return false
}

// The inference agent asks for payment; the operator linking a hold and
// completing the task (outside the bridge) reaches stream and webhook.
func TestA2AInferencePaymentRequired(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 2*time.Minute)
	key := freshKey(t)
	m := master(t, ctx, e)
	sess := newSession(t, ctx, e.c, m, key)
	inf := realmAgent("inference", inference)
	inf.Paid = true
	b := startBridge(t, e, e.c, one(sess), inf)
	c := b.client(t, "inference", sdk.TransportProtocolJSONRPC)
	if card := b.srv.Card("inference"); card.Capabilities.Extensions[len(card.Capabilities.Extensions)-1].URI != a2a.X402ExtensionURI {
		t.Fatalf("card extensions %+v", card.Capabilities.Extensions)
	}
	task := sendText(t, ctx, c, "summarize the grant")
	if task.Status.State != sdk.TaskStateInputRequired {
		t.Fatalf("state %s", task.Status.State)
	}
	meta := task.Status.Message.Metadata
	acc := meta["x402.payment.required"].(map[string]any)["accepts"].([]any)[0].(map[string]any)
	if meta["x402.payment.status"] != "payment-required" || acc["payTo"] != inference || acc["maxAmountRequired"] != "100000" ||
		acc["extra"].(map[string]any)["paymentId"] != string(task.ID) {
		t.Fatalf("payment metadata %v", meta)
	}

	hook := newWebhook(t)
	if _, err := c.CreateTaskPushConfig(ctx, &sdk.PushConfig{TaskID: task.ID, URL: hook.srv.URL, Token: "tok"}); err != nil {
		t.Fatal(err)
	}
	subCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	stream := make(chan string, 16)
	go func() {
		defer close(stream)
		for ev, err := range c.SubscribeToTask(subCtx, &sdk.SubscribeToTaskRequest{ID: task.ID}) {
			if err != nil {
				stream <- "error: " + err.Error()
				return
			}
			switch v := ev.(type) {
			case *sdk.Task:
				stream <- string(v.Status.State)
			case *sdk.TaskStatusUpdateEvent:
				stream <- string(v.Status.State)
			case *sdk.TaskArtifactUpdateEvent:
				stream <- "artifact"
			}
		}
	}()
	if s := <-stream; s != string(sdk.TaskStateInputRequired) {
		t.Fatalf("first stream event %s", s)
	}

	// Pay: the grant agent holds the price for the task, the operator (test1,
	// the realm's deployer) links the hold, then completes.
	gid, _, err := e.c.CallWith(ctx, m, chain.TxOpts{Send: "2000000ugnot"}, behalf, "OpenGrant",
		key.Key().String(), "session", "budget=2000000;max=1000000;payees="+inference, freshKey(t).Key().String(),
		strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10))
	if err != nil {
		t.Fatal(err)
	}
	deadline := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	if r, _, err := e.c.Call(ctx, sess, behalf, "Authorize", gid, inference, "100000", string(task.ID), deadline, infer.InputRef("summarize the grant")); err != nil || r != "ok:"+gid+"/"+string(task.ID) {
		t.Fatalf("Authorize %q, %v", r, err)
	}
	if r, _, err := e.c.Call(ctx, e.test1, inference, "MarkPaid", string(task.ID), gid+"/"+string(task.ID)); err != nil || !strings.Contains(r, "TASK_STATE_WORKING") {
		t.Fatalf("MarkPaid %q, %v", r, err)
	}
	if s := <-stream; s != string(sdk.TaskStateWorking) {
		t.Fatalf("after MarkPaid: %s", s)
	}
	if r, _, err := e.c.Call(ctx, e.test1, inference, "Complete", string(task.ID), "abc", "data:text/plain,the summary"); err != nil || !strings.Contains(r, "TASK_STATE_COMPLETED") {
		t.Fatalf("Complete %q, %v", r, err)
	}
	var rest []string
	for s := range stream {
		rest = append(rest, s)
	}
	if strings.Join(rest, " ") != "artifact TASK_STATE_COMPLETED" {
		t.Fatalf("after Complete: %v", rest)
	}
	got, err := c.GetTask(ctx, &sdk.GetTaskRequest{ID: task.ID})
	if err != nil || got.Status.State != sdk.TaskStateCompleted || got.Artifacts[0].Parts[0].Text() != "the summary" || gnoMeta(got)["paymentId"] != string(task.ID) {
		t.Fatalf("GetTask %+v, %v", got, err)
	}
	waitFor(t, 10*time.Second, "push notifications", func() bool {
		return hook.saw("TASK_STATE_WORKING") && hook.saw("TASK_STATE_COMPLETED")
	})
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for !ok() {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// An over-threshold Authorize creates an approval task the approvals agent
// serves; the grant agent's session may cancel it.
func TestA2AApprovalTask(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 2*time.Minute)
	key := freshKey(t)
	m := master(t, ctx, e)
	sess := newSession(t, ctx, e.c, m, key)
	b := startBridge(t, e, e.c, one(sess), a2a.AgentConfig{Name: "approvals", Realm: behalf, Kind: a2a.KindApprovals})
	c := b.client(t, "approvals", sdk.TransportProtocolHTTPJSON)

	payee := freshKey(t).Key().String()
	gid, _, err := e.c.CallWith(ctx, m, chain.TxOpts{Send: "3000000ugnot"}, behalf, "OpenGrant",
		key.Key().String(), "session", "budget=3000000;max=2000000;approve_above=1000000;payees="+payee,
		freshKey(t).Key().String(), strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10))
	if err != nil {
		t.Fatal(err)
	}
	pid := token("big")
	r, _, err := e.c.Call(ctx, sess, behalf, "Authorize", gid, payee, "1500000", pid, strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10), "")
	id, ok := strings.CutPrefix(r, "needs_approval:")
	if err != nil || !ok || !strings.HasPrefix(id, gid+"."+pid+".") {
		t.Fatalf("Authorize %q, %v", r, err)
	}
	// The task arrives from the ApprovalRequested event, not from a read.
	waitFor(t, 20*time.Second, "approval task in ListTasks", func() bool {
		l, err := c.ListTasks(ctx, &sdk.ListTasksRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for _, task := range l.Tasks {
			if task.ID == sdk.TaskID(id) {
				return true
			}
		}
		return false
	})
	task, err := c.GetTask(ctx, &sdk.GetTaskRequest{ID: sdk.TaskID(id)})
	if err != nil || task.Status.State != sdk.TaskStateInputRequired || task.ContextID != gid {
		t.Fatalf("GetTask %+v, %v", task, err)
	}
	if g := gnoMeta(task); g["payee"] != payee || g["amount"] != float64(1500000) || g["client"] != key.Key().String() || g["skill"] != "approval" {
		t.Fatalf("metadata %v", g)
	}
	if _, err := c.GetTask(ctx, &sdk.GetTaskRequest{ID: sdk.TaskID(gid + "." + pid + ".999999")}); !errors.Is(err, sdk.ErrTaskNotFound) {
		t.Fatalf("stale seq: %v", err)
	}
	canceled, err := c.CancelTask(ctx, &sdk.CancelTaskRequest{ID: sdk.TaskID(id)})
	if err != nil || canceled.Status.State != sdk.TaskStateCanceled {
		t.Fatalf("CancelTask %+v, %v", canceled, err)
	}
	onChain, err := e.c.QEvalCall(ctx, behalf, "GetTaskStatus", id)
	if err != nil || !strings.Contains(onChain, `"TASK_STATE_CANCELED"`) {
		t.Fatalf("chain %s, %v", onChain, err)
	}
}

// Review focus #3: tasks of one agent are never visible through another.
func TestA2AAgentIsolation(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, time.Minute)
	sess := newSession(t, ctx, e.c, master(t, ctx, e), freshKey(t))
	other := newSession(t, ctx, e.c, master(t, ctx, e), freshKey(t))
	b := startBridge(t, e, e.c, map[string]chain.Signer{"agent": sess, "other": other},
		realmAgent("echo", echo), realmAgent("names", names))
	ec, nc := b.client(t, "echo", sdk.TransportProtocolJSONRPC), b.client(t, "names", sdk.TransportProtocolJSONRPC)
	et := sendText(t, ctx, ec, "input mine")
	// Another client of the same agent: neither sees nor touches the task.
	oc := b.clientAs(t, "other", "echo", sdk.TransportProtocolHTTPJSON)
	if _, err := oc.GetTask(ctx, &sdk.GetTaskRequest{ID: et.ID}); !errors.Is(err, sdk.ErrTaskNotFound) {
		t.Fatalf("other client GetTask: %v", err)
	}
	if _, err := oc.CancelTask(ctx, &sdk.CancelTaskRequest{ID: et.ID}); !errors.Is(err, sdk.ErrTaskNotFound) {
		t.Fatalf("other client CancelTask: %v", err)
	}
	if l, err := oc.ListTasks(ctx, &sdk.ListTasksRequest{}); err != nil || len(l.Tasks) != 0 {
		t.Fatalf("other client ListTasks %+v, %v", l, err)
	}
	if ot := sendText(t, ctx, oc, "theirs"); gnoMeta(ot)["client"] != other.Key().String() {
		t.Fatalf("other client's task signed by %v", gnoMeta(ot)["client"])
	}
	nt := sendText(t, ctx, nc, "lookup: test1")
	for _, tc := range []struct {
		name       string
		c          *a2aclient.Client
		own, other sdk.TaskID
	}{{"echo", ec, et.ID, nt.ID}, {"names", nc, nt.ID, et.ID}} {
		l, err := tc.c.ListTasks(ctx, &sdk.ListTasksRequest{})
		if err != nil || len(l.Tasks) != 1 || l.Tasks[0].ID != tc.own {
			t.Fatalf("%s ListTasks %+v, %v", tc.name, l, err)
		}
		if _, err := tc.c.GetTask(ctx, &sdk.GetTaskRequest{ID: tc.other}); !errors.Is(err, sdk.ErrTaskNotFound) {
			t.Fatalf("%s GetTask(other): %v", tc.name, err)
		}
		for ev, err := range tc.c.SubscribeToTask(ctx, &sdk.SubscribeToTaskRequest{ID: tc.other}) {
			if !errors.Is(err, sdk.ErrTaskNotFound) {
				t.Fatalf("%s SubscribeToTask(other): %T %v", tc.name, ev, err)
			}
		}
	}
}

// Review focus #1: the bridge lost the SubmitTask broadcast result and showed
// WORKING (pending); the tx failed on chain, so the client ends at FAILED and
// the chain has no task.
func TestA2AFailedSubmitAfterPending(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 2*time.Minute)
	lossy := &lossyChain{Client: e.c}
	b := startBridge(t, e, lossy, one(newSession(t, ctx, e.c, master(t, ctx, e), freshKey(t))), realmAgent("echo", echo))
	c := b.client(t, "echo", sdk.TransportProtocolJSONRPC)
	lossy.lose.Store(1)
	var trail []string
	var id sdk.TaskID
	var hash string
	for ev, err := range c.SendStreamingMessage(ctx, &sdk.SendMessageRequest{Message: sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart("lost"))}) {
		if err != nil {
			t.Fatal(err)
		}
		switch v := ev.(type) {
		case *sdk.Task:
			id = v.ID
			trail = append(trail, string(v.Status.State))
		case *sdk.TaskStatusUpdateEvent:
			g, _ := v.Metadata["gno"].(map[string]any)
			if g["pending"] == true {
				hash, _ = g["txHash"].(string)
				trail = append(trail, string(v.Status.State)+"(pending)")
			} else {
				trail = append(trail, string(v.Status.State))
			}
		}
	}
	if got := strings.Join(trail, " "); got != "TASK_STATE_SUBMITTED TASK_STATE_WORKING(pending) TASK_STATE_FAILED" || hash == "" {
		t.Fatalf("trail %s, hash %q", got, hash)
	}
	st, err := e.c.TxResult(ctx, hash)
	if err != nil || st == nil || st.Err == nil {
		t.Fatalf("tx %s: %+v, %v", hash, st, err)
	}
	if onChain, err := e.c.QEvalCall(ctx, echo, "GetTaskStatus", string(id)); err != nil || onChain != "{}" {
		t.Fatalf("chain task %s, %v", onChain, err)
	}
	got, err := c.GetTask(ctx, &sdk.GetTaskRequest{ID: id})
	if err != nil || got.Status.State != sdk.TaskStateFailed || !strings.Contains(got.Status.Message.Parts[0].Text(), hash) {
		t.Fatalf("GetTask %+v, %v", got, err)
	}
	// The same lost-result path with a tx that does commit ends COMPLETED.
	lossy.lose.Store(0)
	if ok := sendText(t, ctx, c, "fine"); ok.Status.State != sdk.TaskStateCompleted {
		t.Fatalf("next task %s", ok.Status.State)
	}
}

// behalfd verify-card exits 0 for echo and 1 when the served card's skills
// differ from the realm's.
func TestVerifyCardEcho(t *testing.T) {
	e := setup(t)
	bin := filepath.Join(t.TempDir(), "behalfd")
	if out, err := exec.Command("go", "build", "-o", bin, "../cmd/behalfd").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	rpc := getenv("BEHALF_RPC", "http://127.0.0.1:26657")
	out, err := exec.Command(bin, "verify-card", "-rpc", rpc, echo).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "card matches") {
		t.Fatalf("verify-card echo: %v\n%s", err, out)
	}
	b := startBridge(t, e, e.c, one(e.test1), realmAgent("echo", echo))
	out, err = exec.Command(bin, "verify-card", "-rpc", rpc, "-card", b.url+"/agents/echo/.well-known/agent-card.json", echo).CombinedOutput()
	if err != nil {
		t.Fatalf("verify-card served echo card: %v\n%s", err, out)
	}
	card := *b.srv.Card("echo")
	card.Skills = append(append([]sdk.AgentSkill{}, card.Skills...), sdk.AgentSkill{ID: "translate", Name: "Translate", Description: "not in the realm"})
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(card) }))
	defer fake.Close()
	out, err = exec.Command(bin, "verify-card", "-rpc", rpc, "-card", fake.URL, echo).CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || !strings.Contains(string(out), "MISMATCH") {
		t.Fatalf("verify-card with extra skill: %v\n%s", err, out)
	}
}
