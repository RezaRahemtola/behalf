package a2a

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"
	"github.com/gnolang/gno/tm2/pkg/crypto/bip39"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
)

const (
	namesCard     = `{"name":"names","description":"Names.","version":"1.0.0","supportedInterfaces":[],"capabilities":{},"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"],"skills":[{"id":"lookup","name":"Lookup","description":"Looks up.","tags":[]},{"id":"available","name":"Available","description":"Checks.","tags":[]}],"extensions":[]}`
	approvalsCard = `{"name":"Behalf approvals","description":"Approvals.","version":"0.1.0","supportedInterfaces":[],"capabilities":{},"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"],"skills":[{"id":"approval","name":"Payment approval","description":"Asks.","tags":[]}],"extensions":[]}`
	test1Mnemonic = "source bonus chronic canvas draft south burst lottery vacant surface solve popular case indicate oppose farm nothing bullet exhibit title speed wink action roast"
	aliceToken    = "alice-token-0123456789"
	bobToken      = "bob-token-0123456789"
)

// signers: alice is gnodev's test1, bob a fixed second key.
func testSigners(t *testing.T) (alice, bob chain.Signer) {
	t.Helper()
	a, err := chain.MnemonicSigner(test1Mnemonic)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := bip39.NewMnemonic(bytes.Repeat([]byte{7}, 32))
	b, err := chain.MnemonicSigner(m)
	if err != nil {
		t.Fatal(err)
	}
	return a, b
}

// withClient sets the on-chain client of a realmJSON task.
func withClient(js, key string) string {
	return strings.Replace(js, `"client":"g1client"`, `"client":"`+key+`"`, 1)
}

// fakeRealm is an echo-like realm: tasks by id, SubmitTask completes unless
// the input starts with "input".
type fakeRealm struct {
	card  string
	tasks map[string]string
	calls []string
}

// fakeChain is an in-memory chain. submit, when set, replaces SubmitTask.
type fakeChain struct {
	mu     sync.Mutex
	realms map[string]*fakeRealm
	txs    map[string]*chain.TxStatus
	submit func(pkg, id, ctxID, input string) (string, string, error)
	n      int
	// cancelReason, when set, is r/approvals' CancelTask refusal.
	cancelReason string
}

func newFakeChain() *fakeChain {
	return &fakeChain{
		realms: map[string]*fakeRealm{
			"r/echo":      {card: echoCard, tasks: map[string]string{}},
			"r/names":     {card: namesCard, tasks: map[string]string{}},
			"r/approvals": {card: approvalsCard, tasks: map[string]string{}},
		},
		txs: map[string]*chain.TxStatus{},
	}
}

func (f *fakeChain) set(pkg, id, js string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.realms[pkg].tasks[id] = js
}

func (f *fakeChain) commit(hash string, st *chain.TxStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.txs[hash] = st
}

func (f *fakeChain) callCount(pkg string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.realms[pkg].calls)
}

func (f *fakeChain) setSubmit(fn func(pkg, id, ctxID, input string) (string, string, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.submit = fn
}

func (f *fakeChain) CallWith(ctx context.Context, s chain.Signer, o chain.TxOpts, pkg, fn string, args ...string) (string, string, error) {
	f.mu.Lock()
	f.n++
	hash := fmt.Sprintf("tx%d", f.n)
	r := f.realms[pkg]
	r.calls = append(r.calls, fn)
	submit := f.submit
	f.mu.Unlock()
	key := s.Key().String()
	switch fn {
	case "SubmitTask":
		id, input := args[0], args[3]
		if submit != nil {
			return submit(pkg, id, args[2], input)
		}
		js := realmJSON(id, args[2], "data:text/plain,"+input, "TASK_STATE_SUBMITTED", "TASK_STATE_WORKING", "TASK_STATE_COMPLETED")
		if strings.HasPrefix(input, "input") {
			js = realmJSON(id, args[2], "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED")
		}
		js = withClient(js, key)
		f.set(pkg, id, js)
		return js, hash, nil
	case "CancelTask":
		f.mu.Lock()
		defer f.mu.Unlock()
		old, ok := r.tasks[args[0]]
		if !ok {
			return "not_found", hash, nil
		}
		if pkg == "r/approvals" && f.cancelReason != "" {
			return f.cancelReason, hash, nil
		}
		ct, _ := parseChainTask(old)
		js := withClient(realmJSON(args[0], ct.ContextID, "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED", "TASK_STATE_CANCELED"), key)
		r.tasks[args[0]] = js
		if pkg == "r/approvals" {
			return "ok", hash, nil
		}
		return `{"id":"` + args[0] + `","status":{"state":"TASK_STATE_CANCELED"}}`, hash, nil
	}
	return "", hash, fmt.Errorf("unexpected call %s", fn)
}

func (f *fakeChain) QEvalCall(ctx context.Context, pkg, fn string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.realms[pkg]
	switch fn {
	case "AgentCard":
		return r.card, nil
	case "GetTaskStatus":
		if js, ok := r.tasks[args[0]]; ok {
			return js, nil
		}
		return "{}", nil
	case "Reply":
		r.calls = append(r.calls, fn)
		return args[0], nil
	}
	return "", fmt.Errorf("unexpected qeval %s", fn)
}

func (f *fakeChain) TxResult(ctx context.Context, hash string) (*chain.TxStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.txs[hash], nil
}

type testServer struct {
	srv        *Server
	http       *httptest.Server
	alice, bob chain.Signer
}

// newTestServer serves echo, names and approvals for two clients: alice
// (test1, or aliceSigner) and bob.
func newTestServer(t *testing.T, c Chain, aliceSigner *chain.Signer, tune ...func(*Config)) *testServer {
	t.Helper()
	alice, bob := testSigners(t)
	if aliceSigner != nil {
		alice = *aliceSigner
	}
	hs := httptest.NewUnstartedServer(nil)
	cfg := Config{
		BaseURL: "http://" + hs.Listener.Addr().String(), ChainID: "dev", Escrow: "r/approvals", Default: "echo",
		PollInterval: 20 * time.Millisecond, ResolveTimeout: time.Second,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Agents: []AgentConfig{
			{Name: "echo", Realm: "r/echo", Kind: KindRealm, TCK: true},
			{Name: "names", Realm: "r/names", Kind: KindRealm},
			{Name: "approvals", Realm: "r/approvals", Kind: KindApprovals},
		},
		Clients: []ClientConfig{
			{Name: "alice", TokenHash: sha256.Sum256([]byte(aliceToken)), Signer: alice},
			{Name: "bob", TokenHash: sha256.Sum256([]byte(bobToken)), Signer: bob},
		},
	}
	for _, f := range tune {
		f(&cfg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv, err := New(ctx, c, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	hs.Config.Handler = srv.Handler()
	hs.Start()
	go srv.Run(ctx)
	t.Cleanup(func() { cancel(); hs.Close() })
	return &testServer{srv: srv, http: hs, alice: alice, bob: bob}
}

// bearer adds a token to every request.
type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

// client is a stock a2a-go client of the agent, authenticated as alice.
func (ts *testServer) client(t *testing.T, agent string, transport sdk.TransportProtocol) *a2aclient.Client {
	return ts.clientAs(t, agent, transport, aliceToken)
}

func (ts *testServer) clientAs(t *testing.T, agent string, transport sdk.TransportProtocol, token string) *a2aclient.Client {
	t.Helper()
	ctx := context.Background()
	card, err := agentcard.DefaultResolver.Resolve(ctx, ts.srv.URL(agent))
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{Transport: bearer{token, http.DefaultTransport}}
	c, err := a2aclient.NewFromCard(ctx, card,
		a2aclient.WithJSONRPCTransport(hc), a2aclient.WithRESTTransport(hc),
		a2aclient.WithConfig(a2aclient.Config{PreferredTransports: []sdk.TransportProtocol{transport}}))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func userMsg(text string) *sdk.Message {
	return sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart(text))
}

func send(t *testing.T, c *a2aclient.Client, text string) *sdk.Task {
	t.Helper()
	res, err := c.SendMessage(context.Background(), &sdk.SendMessageRequest{Message: userMsg(text)})
	if err != nil {
		t.Fatal(err)
	}
	task, ok := res.(*sdk.Task)
	if !ok {
		t.Fatalf("result %T", res)
	}
	return task
}

func getState(t *testing.T, c *a2aclient.Client, id sdk.TaskID) sdk.TaskState {
	t.Helper()
	got, err := c.GetTask(context.Background(), &sdk.GetTaskRequest{ID: id})
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	return got.Status.State
}

func TestSendGetListPerTransport(t *testing.T) {
	ts := newTestServer(t, newFakeChain(), nil)
	for _, tr := range []sdk.TransportProtocol{sdk.TransportProtocolJSONRPC, sdk.TransportProtocolHTTPJSON} {
		c := ts.client(t, "echo", tr)
		task := send(t, c, "hello")
		if task.Status.State != sdk.TaskStateCompleted || task.Artifacts[0].Parts[0].Text() != "hello" {
			t.Fatalf("%s: %+v", tr, task)
		}
		got, err := c.GetTask(context.Background(), &sdk.GetTaskRequest{ID: task.ID})
		if err != nil || got.Status.State != sdk.TaskStateCompleted || got.History[0].Parts[0].Text() != "hello" {
			t.Fatalf("%s: GetTask %+v, %v", tr, got, err)
		}
		if g := got.Metadata["gno"].(map[string]any); g["client"] != ts.alice.Key().String() {
			t.Fatalf("%s: chain client %v", tr, g["client"])
		}
	}
}

func TestTaskInput(t *testing.T) {
	ts := newTestServer(t, newFakeChain(), nil)
	task := send(t, ts.client(t, "echo", sdk.TransportProtocolJSONRPC), "hello")
	if in, ok := ts.srv.TaskInput("echo", string(task.ID)); !ok || in != "hello" {
		t.Fatalf("TaskInput %q %v", in, ok)
	}
	for _, c := range [][2]string{{"names", string(task.ID)}, {"echo", "nope"}, {"nope", string(task.ID)}} {
		if _, ok := ts.srv.TaskInput(c[0], c[1]); ok {
			t.Fatalf("TaskInput%v found", c)
		}
	}
}

func TestAuthRequired(t *testing.T) {
	ts := newTestServer(t, newFakeChain(), nil, func(c *Config) { c.RateLimit = RateLimit{PerSecond: 1, Burst: 2} })
	base := ts.srv.URL("echo")
	for _, path := range []string{"", "/.well-known/agent-card.json"} {
		resp, err := http.Get(base + path)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("card %q: %v %v", path, resp, err)
		}
		resp.Body.Close()
	}
	card := ts.srv.Card("echo")
	if _, ok := card.SecuritySchemes[bearerScheme]; !ok || len(card.SecurityRequirements) != 1 {
		t.Fatalf("card security %+v %+v", card.SecuritySchemes, card.SecurityRequirements)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{"id":"x"}}`
	for _, tc := range []struct{ path, auth string }{{"", ""}, {"", "Bearer wrong"}, {"/tasks/x", ""}} {
		method := "POST"
		if tc.path != "" {
			method = "GET"
		}
		req, _ := http.NewRequest(method, base+tc.path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") == "" {
			t.Fatalf("%+v: %v %v", tc, resp, err)
		}
		resp.Body.Close()
	}
	codes := []int{}
	for range 3 {
		req, _ := http.NewRequest("POST", base, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		codes = append(codes, resp.StatusCode)
	}
	if fmt.Sprint(codes) != "[200 200 429]" {
		t.Fatalf("rate limit codes %v", codes)
	}
}

// Tasks belong to the client whose key signed them.
func TestClientIsolation(t *testing.T) {
	fc := newFakeChain()
	ts := newTestServer(t, fc, nil)
	ctx := context.Background()
	alice := ts.client(t, "echo", sdk.TransportProtocolJSONRPC)
	bob := ts.clientAs(t, "echo", sdk.TransportProtocolHTTPJSON, bobToken)
	task := send(t, alice, "input mine")
	if _, err := bob.GetTask(ctx, &sdk.GetTaskRequest{ID: task.ID}); !errors.Is(err, sdk.ErrTaskNotFound) {
		t.Fatalf("bob GetTask: %v", err)
	}
	if _, err := bob.CancelTask(ctx, &sdk.CancelTaskRequest{ID: task.ID}); !errors.Is(err, sdk.ErrTaskNotFound) {
		t.Fatalf("bob CancelTask: %v", err)
	}
	msg := userMsg("hijack")
	msg.TaskID = task.ID
	if _, err := bob.SendMessage(ctx, &sdk.SendMessageRequest{Message: msg}); !errors.Is(err, sdk.ErrTaskNotFound) {
		t.Fatalf("bob continue: %v", err)
	}
	if l, err := bob.ListTasks(ctx, &sdk.ListTasksRequest{}); err != nil || len(l.Tasks) != 0 {
		t.Fatalf("bob ListTasks %+v, %v", l, err)
	}
	bt := send(t, bob, "his")
	if g := bt.Metadata["gno"].(map[string]any); g["client"] != ts.bob.Key().String() {
		t.Fatalf("bob's task signed by %v", g["client"])
	}
	if l, err := alice.ListTasks(ctx, &sdk.ListTasksRequest{}); err != nil || len(l.Tasks) != 1 || l.Tasks[0].ID != task.ID {
		t.Fatalf("alice ListTasks %+v, %v", l, err)
	}
	if s := getState(t, alice, task.ID); s != sdk.TaskStateInputRequired {
		t.Fatalf("alice task %s", s)
	}
}

func TestMaxOpenTasks(t *testing.T) {
	ts := newTestServer(t, newFakeChain(), nil, func(c *Config) { c.MaxOpenTasks = 2 })
	c := ts.client(t, "echo", sdk.TransportProtocolJSONRPC)
	send(t, c, "input 1")
	send(t, c, "input 2")
	send(t, ts.clientAs(t, "echo", sdk.TransportProtocolJSONRPC, bobToken), "input bob")
	if _, err := c.SendMessage(context.Background(), &sdk.SendMessageRequest{Message: userMsg("input 3")}); err == nil || !strings.Contains(err.Error(), "open tasks") {
		t.Fatalf("third open task: %v", err)
	}
}

// Review focus #3: one process, several agents, no task crosses cards.
func TestAgentIsolation(t *testing.T) {
	ts := newTestServer(t, newFakeChain(), nil)
	ctx := context.Background()
	echo, names := ts.client(t, "echo", sdk.TransportProtocolJSONRPC), ts.client(t, "names", sdk.TransportProtocolHTTPJSON)
	et := send(t, echo, "e")
	nt := send(t, names, "lookup: alice")
	if g := nt.Metadata["gno"].(map[string]any); g["realm"] != "r/names" {
		t.Fatalf("names task realm %v", g["realm"])
	}
	for _, tc := range []struct {
		c          *a2aclient.Client
		own, other sdk.TaskID
	}{{echo, et.ID, nt.ID}, {names, nt.ID, et.ID}} {
		l, err := tc.c.ListTasks(ctx, &sdk.ListTasksRequest{})
		if err != nil || len(l.Tasks) != 1 || l.Tasks[0].ID != tc.own {
			t.Fatalf("ListTasks %+v, %v", l, err)
		}
		if _, err := tc.c.GetTask(ctx, &sdk.GetTaskRequest{ID: tc.other}); !errors.Is(err, sdk.ErrTaskNotFound) {
			t.Fatalf("GetTask of other agent's task: %v", err)
		}
		if _, err := tc.c.CancelTask(ctx, &sdk.CancelTaskRequest{ID: tc.other}); !errors.Is(err, sdk.ErrTaskNotFound) {
			t.Fatalf("CancelTask of other agent's task: %v", err)
		}
	}
	l, err := ts.client(t, "approvals", sdk.TransportProtocolJSONRPC).ListTasks(ctx, &sdk.ListTasksRequest{})
	if err != nil || l.Tasks == nil || len(l.Tasks) != 0 {
		t.Fatalf("approvals ListTasks %+v, %v", l, err)
	}
}

// Messages that change nothing on chain never turn an existing task FAILED:
// refused before execution, or restored to the chain state.
func TestContinuationRefusalsKeepChainState(t *testing.T) {
	fc := newFakeChain()
	ts := newTestServer(t, fc, nil)
	ctx := context.Background()
	c := ts.client(t, "echo", sdk.TransportProtocolJSONRPC)
	task := send(t, c, "input please")
	cont := func(parts ...*sdk.Part) *sdk.Message {
		m := sdk.NewMessage(sdk.MessageRoleUser, parts...)
		m.TaskID = task.ID
		return m
	}
	badSkill := cont(sdk.NewTextPart("x"))
	badSkill.Metadata = map[string]any{"skill": "nope"}
	data := sdk.NewDataPart(map[string]any{"a": 1})
	for name, m := range map[string]*sdk.Message{
		"unknown skill": badSkill,
		"input > 1024":  cont(sdk.NewTextPart(strings.Repeat("x", 1025))),
		"non-text part": cont(data),
	} {
		if _, err := c.SendMessage(ctx, &sdk.SendMessageRequest{Message: m}); err == nil {
			t.Fatalf("%s accepted", name)
		}
		if s := getState(t, c, task.ID); s != sdk.TaskStateInputRequired {
			t.Fatalf("%s: task %s", name, s)
		}
	}
	for name, submit := range map[string]func(pkg, id, ctxID, input string) (string, string, error){
		"refused by realm": func(string, string, string, string) (string, string, error) { return "bad_state", "h1", nil },
		"tx error": func(string, string, string, string) (string, string, error) {
			return "", "h2", &chain.TxError{Hash: "h2", Phase: "check", Log: "insufficient funds"}
		},
	} {
		fc.setSubmit(submit)
		res, err := c.SendMessage(ctx, &sdk.SendMessageRequest{Message: cont(sdk.NewTextPart("more"))})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := res.(*sdk.Task)
		if got.Status.State != sdk.TaskStateInputRequired || got.Metadata["gno"].(map[string]any)["error"] == nil {
			t.Fatalf("%s: %+v", name, got)
		}
		if s := getState(t, c, task.ID); s != sdk.TaskStateInputRequired {
			t.Fatalf("%s: task %s", name, s)
		}
	}
	fc.setSubmit(nil)
	if done := send(t, c, "fresh"); done.Status.State != sdk.TaskStateCompleted {
		t.Fatalf("next task %s", done.Status.State)
	}
	// The task still continues normally.
	res, err := c.SendMessage(ctx, &sdk.SendMessageRequest{Message: cont(sdk.NewTextPart("ok"))})
	if err != nil || res.(*sdk.Task).Status.State != sdk.TaskStateCompleted {
		t.Fatalf("continue: %v %v", res, err)
	}
}

// Review focus #1: a SubmitTask whose broadcast outcome is lost is shown as
// pending WORKING, then as what the chain says: FAILED when the tx failed.
func TestUnknownOutcomeFailedTx(t *testing.T) {
	fc := newFakeChain()
	fc.submit = func(pkg, id, ctxID, input string) (string, string, error) {
		go func() {
			time.Sleep(100 * time.Millisecond)
			fc.commit("lost1", &chain.TxStatus{Height: 9, Err: &chain.TxError{Hash: "lost1", Phase: "deliver", Log: "out of gas"}})
		}()
		return "", "lost1", &chain.UnknownError{Hash: "lost1", Err: errors.New("rpc reset")}
	}
	ts := newTestServer(t, fc, nil)
	c := ts.client(t, "echo", sdk.TransportProtocolJSONRPC)
	var states []string
	var id sdk.TaskID
	for ev, err := range c.SendStreamingMessage(context.Background(), &sdk.SendMessageRequest{Message: userMsg("x")}) {
		if err != nil {
			t.Fatal(err)
		}
		switch v := ev.(type) {
		case *sdk.Task:
			id = v.ID
			states = append(states, string(v.Status.State))
		case *sdk.TaskStatusUpdateEvent:
			s := string(v.Status.State)
			if g, _ := v.Metadata["gno"].(map[string]any); g["pending"] == true {
				s += "(pending lost1)"
			}
			states = append(states, s)
		}
	}
	want := "TASK_STATE_SUBMITTED TASK_STATE_WORKING(pending lost1) TASK_STATE_FAILED"
	if got := strings.Join(states, " "); got != want {
		t.Fatalf("states %s, want %s", got, want)
	}
	got, err := c.GetTask(context.Background(), &sdk.GetTaskRequest{ID: id})
	if err != nil || got.Status.State != sdk.TaskStateFailed || !strings.Contains(got.Status.Message.Parts[0].Text(), "out of gas") {
		t.Fatalf("GetTask %+v, %v", got, err)
	}
}

// The lost tx committed after the bridge gave up (FAILED): the poller
// replaces the task with the chain's state.
func TestUnknownOutcomeLateCommit(t *testing.T) {
	fc := newFakeChain()
	ts := newTestServer(t, fc, nil)
	alice := ts.alice.Key().String()
	var lateID, lateCtx string
	fc.setSubmit(func(pkg, id, ctxID, input string) (string, string, error) {
		lateID, lateCtx = id, ctxID
		return "", "lost5", &chain.UnknownError{Hash: "lost5", Err: errors.New("timeout")}
	})
	c := ts.client(t, "echo", sdk.TransportProtocolHTTPJSON)
	task := send(t, c, "late")
	if task.Status.State != sdk.TaskStateFailed {
		t.Fatalf("state %s", task.Status.State)
	}
	fc.set("r/echo", lateID, withClient(realmJSON(lateID, lateCtx, "data:text/plain,late", "TASK_STATE_SUBMITTED", "TASK_STATE_WORKING", "TASK_STATE_COMPLETED"), alice))
	deadline := time.Now().Add(3 * time.Second)
	for {
		st, err := ts.srv.agent("echo").b.hub.store.Get(withPrincipal(context.Background(), ts.srv.clients.list[0]), task.ID)
		if err == nil && st.Task.Status.State == sdk.TaskStateCompleted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cache never reached the late commit: %+v %v", st, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, err := c.GetTask(context.Background(), &sdk.GetTaskRequest{ID: task.ID})
	if err != nil || got.Status.State != sdk.TaskStateCompleted || got.Artifacts[0].Parts[0].Text() != "late" || got.History[0].Parts[0].Text() != "late" {
		t.Fatalf("GetTask %+v, %v", got, err)
	}
}

// The lost tx did commit: the client ends at the chain's state.
func TestUnknownOutcomeCommitted(t *testing.T) {
	fc := newFakeChain()
	ts := newTestServer(t, fc, nil)
	alice := ts.alice.Key().String()
	fc.setSubmit(func(pkg, id, ctxID, input string) (string, string, error) {
		js := withClient(realmJSON(id, ctxID, "data:text/plain,"+input, "TASK_STATE_SUBMITTED", "TASK_STATE_WORKING", "TASK_STATE_COMPLETED"), alice)
		go func() {
			time.Sleep(100 * time.Millisecond)
			fc.set(pkg, id, js)
		}()
		return "", "lost2", &chain.UnknownError{Hash: "lost2", Err: errors.New("timeout")}
	})
	task := send(t, ts.client(t, "echo", sdk.TransportProtocolHTTPJSON), "ok")
	if task.Status.State != sdk.TaskStateCompleted || task.Artifacts[0].Parts[0].Text() != "ok" {
		t.Fatalf("task %+v", task)
	}
	if g := task.Metadata["gno"].(map[string]any); g["pending"] != nil {
		t.Fatalf("still pending: %v", g)
	}
}

// Nothing reached the chain: no task, an error.
func TestTxErrorCreatesNoTask(t *testing.T) {
	fc := newFakeChain()
	fc.submit = func(pkg, id, ctxID, input string) (string, string, error) {
		return "", "bad1", &chain.TxError{Hash: "bad1", Phase: "check", Log: "insufficient funds"}
	}
	ts := newTestServer(t, fc, nil)
	c := ts.client(t, "echo", sdk.TransportProtocolJSONRPC)
	if _, err := c.SendMessage(context.Background(), &sdk.SendMessageRequest{Message: userMsg("x")}); err == nil || !strings.Contains(err.Error(), "insufficient funds") {
		t.Fatalf("err %v", err)
	}
	l, err := c.ListTasks(context.Background(), &sdk.ListTasksRequest{})
	if err != nil || len(l.Tasks) != 0 {
		t.Fatalf("ListTasks %+v, %v", l, err)
	}
	fc.setSubmit(func(pkg, id, ctxID, input string) (string, string, error) { return "bad_request", "ok1", nil })
	if _, err := c.SendMessage(context.Background(), &sdk.SendMessageRequest{Message: userMsg("x")}); !errors.Is(err, sdk.ErrInvalidParams) {
		t.Fatalf("bad_request: %v", err)
	}
}

// A chain change made outside the bridge reaches subscribers by polling.
func TestPollingStreamsOutOfBandChange(t *testing.T) {
	fc := newFakeChain()
	ts := newTestServer(t, fc, nil)
	c := ts.client(t, "echo", sdk.TransportProtocolJSONRPC)
	task := send(t, c, "input please")
	if task.Status.State != sdk.TaskStateInputRequired {
		t.Fatalf("state %s", task.Status.State)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var got []string
	go func() {
		time.Sleep(200 * time.Millisecond)
		fc.set("r/echo", string(task.ID), withClient(realmJSON(string(task.ID), task.ContextID, "data:text/plain,paid", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED", "TASK_STATE_WORKING", "TASK_STATE_COMPLETED"), ts.alice.Key().String()))
	}()
	for ev, err := range c.SubscribeToTask(ctx, &sdk.SubscribeToTaskRequest{ID: task.ID}) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, strings.Join(kinds([]sdk.Event{ev}), ""))
	}
	want := "task:TASK_STATE_INPUT_REQUIRED status:TASK_STATE_WORKING artifact:paid status:TASK_STATE_COMPLETED"
	if strings.Join(got, " ") != want {
		t.Fatalf("stream %v, want %s", got, want)
	}
	// Terminal and unknown tasks are refused before any event.
	for _, id := range []sdk.TaskID{task.ID, "nope"} {
		for ev, err := range c.SubscribeToTask(ctx, &sdk.SubscribeToTaskRequest{ID: id}) {
			if err == nil {
				t.Fatalf("subscribe %s: event %T", id, ev)
			}
		}
	}
}

func TestPushConfigCap(t *testing.T) {
	ts := newTestServer(t, newFakeChain(), nil, func(c *Config) { c.MaxPushConfigs = 2 })
	c := ts.client(t, "echo", sdk.TransportProtocolJSONRPC)
	task := send(t, c, "input please")
	ctx := context.Background()
	for i := range 3 {
		_, err := c.CreateTaskPushConfig(ctx, &sdk.PushConfig{TaskID: task.ID, URL: fmt.Sprintf("https://example.com/h%d", i)})
		if (i < 2) != (err == nil) {
			t.Fatalf("config %d: %v", i, err)
		}
	}
}

func TestSlowSubscriberDropped(t *testing.T) {
	h := newHub(nil, nil, nil, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)))
	slow := h.subscribe("t")
	ev := &sdk.TaskStatusUpdateEvent{TaskID: "t", Status: sdk.TaskStatus{State: sdk.TaskStateWorking}}
	done := make(chan struct{})
	go func() {
		for range subscriberBuffer + 1 {
			h.publish(ev)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("publish blocked on a slow subscriber")
	}
	select {
	case <-slow.dropped:
	default:
		t.Fatal("slow subscriber not dropped")
	}
}

func TestApprovalsCancelOnlyByGrantSession(t *testing.T) {
	fc := newFakeChain()
	id := "7.pay-big.3"
	_, bob := testSigners(t)
	key, _ := chain.MnemonicSigner(test1Mnemonic)
	sess := key.AsSession(bob.Key())
	fc.set("r/approvals", id, withClient(realmJSON(id, "7", "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED"), sess.Key().String()))
	ctx := context.Background()

	// alice signs with the plain key of the same address: not the grant
	// agent's session, refused without a tx.
	plain := key
	ts := newTestServer(t, fc, &plain)
	c := ts.client(t, "approvals", sdk.TransportProtocolJSONRPC)
	if got, err := c.GetTask(ctx, &sdk.GetTaskRequest{ID: sdk.TaskID(id)}); err != nil || got.Status.State != sdk.TaskStateInputRequired {
		t.Fatalf("GetTask %+v, %v", got, err)
	}
	if _, err := c.CancelTask(ctx, &sdk.CancelTaskRequest{ID: sdk.TaskID(id)}); !errors.Is(err, sdk.ErrUnauthorized) {
		t.Fatalf("plain-key cancel: %v", err)
	}
	if n := fc.callCount("r/approvals"); n != 0 {
		t.Fatalf("%d txs sent", n)
	}
	// Not someone else's task to see.
	if _, err := ts.clientAs(t, "approvals", sdk.TransportProtocolJSONRPC, bobToken).GetTask(ctx, &sdk.GetTaskRequest{ID: sdk.TaskID(id)}); !errors.Is(err, sdk.ErrTaskNotFound) {
		t.Fatalf("bob GetTask: %v", err)
	}
	// No message can create or continue an approval task.
	m := userMsg("x")
	m.TaskID = sdk.TaskID(id)
	for _, msg := range []*sdk.Message{userMsg("x"), m} {
		if _, err := c.SendMessage(ctx, &sdk.SendMessageRequest{Message: msg}); !errors.Is(err, sdk.ErrUnsupportedOperation) {
			t.Fatalf("send to approvals: %v", err)
		}
	}
	if s := getState(t, c, sdk.TaskID(id)); s != sdk.TaskStateInputRequired {
		t.Fatalf("after send: %s", s)
	}

	// The grant agent's session key: cancelled on chain.
	ts2 := newTestServer(t, fc, &sess)
	got, err := ts2.client(t, "approvals", sdk.TransportProtocolHTTPJSON).CancelTask(ctx, &sdk.CancelTaskRequest{ID: sdk.TaskID(id)})
	if err != nil || got.Status.State != sdk.TaskStateCanceled {
		t.Fatalf("session cancel %+v, %v", got, err)
	}
}

// An approval request that lapsed before the agent's cancel can no longer be
// canceled: not an invalid request.
func TestApprovalsCancelExpired(t *testing.T) {
	fc := newFakeChain()
	id := "7.pay-big.3"
	_, bob := testSigners(t)
	key, _ := chain.MnemonicSigner(test1Mnemonic)
	sess := key.AsSession(bob.Key())
	fc.set("r/approvals", id, withClient(realmJSON(id, "7", "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED"), sess.Key().String()))
	fc.cancelReason = "expired"
	c := newTestServer(t, fc, &sess).client(t, "approvals", sdk.TransportProtocolJSONRPC)
	_, err := c.CancelTask(context.Background(), &sdk.CancelTaskRequest{ID: sdk.TaskID(id)})
	if !errors.Is(err, sdk.ErrTaskNotCancelable) || errors.Is(err, sdk.ErrInvalidParams) {
		t.Fatalf("expired cancel: %v", err)
	}
	if e := (&reasonError{Code: "expired"}).sdkError(); !errors.Is(e, sdk.ErrInvalidParams) {
		t.Fatalf("other calls keep invalid params: %v", e)
	}
}

// A continuation whose lost tx failed leaves the task in its chain state.
func TestUnknownOutcomeContinuationRestored(t *testing.T) {
	fc := newFakeChain()
	ts := newTestServer(t, fc, nil)
	c := ts.client(t, "echo", sdk.TransportProtocolJSONRPC)
	task := send(t, c, "input please")
	fc.setSubmit(func(pkg, id, ctxID, input string) (string, string, error) {
		fc.commit("lost3", &chain.TxStatus{Height: 9, Err: &chain.TxError{Hash: "lost3", Phase: "deliver", Log: "out of gas"}})
		return "", "lost3", &chain.UnknownError{Hash: "lost3", Err: errors.New("rpc reset")}
	})
	msg := userMsg("more")
	msg.TaskID = task.ID
	var states []string
	var last map[string]any
	for ev, err := range c.SendStreamingMessage(context.Background(), &sdk.SendMessageRequest{Message: msg}) {
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := ev.(*sdk.TaskStatusUpdateEvent); ok {
			states = append(states, string(v.Status.State))
			last, _ = v.Metadata["gno"].(map[string]any)
		}
	}
	if got := strings.Join(states, " "); got != "TASK_STATE_WORKING TASK_STATE_INPUT_REQUIRED" {
		t.Fatalf("states %s", got)
	}
	if e, _ := last["error"].(string); !strings.Contains(e, "out of gas") || last["pending"] != nil {
		t.Fatalf("restoring event metadata %v", last)
	}
	got, err := c.GetTask(context.Background(), &sdk.GetTaskRequest{ID: task.ID})
	if err != nil || got.Status.State != sdk.TaskStateInputRequired || got.Metadata["gno"].(map[string]any)["pending"] != nil {
		t.Fatalf("GetTask %+v, %v", got, err)
	}
}

// A cancel whose lost tx failed is an error; the task is unchanged.
func TestUnknownOutcomeCancelFailed(t *testing.T) {
	lossy := &cancelLost{fakeChain: newFakeChain()}
	ts := newTestServer(t, lossy, nil)
	c := ts.client(t, "echo", sdk.TransportProtocolHTTPJSON)
	task := send(t, c, "input please")
	lossy.on.Store(true)
	if _, err := c.CancelTask(context.Background(), &sdk.CancelTaskRequest{ID: task.ID}); err == nil || !strings.Contains(err.Error(), "out of gas") {
		t.Fatalf("cancel: %v", err)
	}
	if s := getState(t, c, task.ID); s != sdk.TaskStateInputRequired {
		t.Fatalf("GetTask %s", s)
	}
}

// cancelLost loses CancelTask results once on is set; the txs fail.
type cancelLost struct {
	*fakeChain
	on atomic.Bool
}

func (c *cancelLost) CallWith(ctx context.Context, s chain.Signer, o chain.TxOpts, pkg, fn string, args ...string) (string, string, error) {
	if fn != "CancelTask" || !c.on.Load() {
		return c.fakeChain.CallWith(ctx, s, o, pkg, fn, args...)
	}
	c.commit("lost4", &chain.TxStatus{Height: 9, Err: &chain.TxError{Hash: "lost4", Phase: "deliver", Log: "out of gas"}})
	return "", "lost4", &chain.UnknownError{Hash: "lost4", Err: errors.New("rpc reset")}
}

func TestClientConfigRejectsSharedIdentity(t *testing.T) {
	alice, bob := testSigners(t)
	ta, tb := sha256.Sum256([]byte(aliceToken)), sha256.Sum256([]byte(bobToken))
	for name, cs := range map[string][]ClientConfig{
		"same key":   {{Name: "a", TokenHash: ta, Signer: alice}, {Name: "b", TokenHash: tb, Signer: alice}},
		"same token": {{Name: "a", TokenHash: ta, Signer: alice}, {Name: "b", TokenHash: ta, Signer: bob}},
		"same name":  {{Name: "a", TokenHash: ta, Signer: alice}, {Name: "a", TokenHash: tb, Signer: bob}},
		"no token":   {{Name: "a", Signer: alice}},
	} {
		_, err := New(context.Background(), newFakeChain(), nil, Config{
			BaseURL: "http://x", Agents: []AgentConfig{{Name: "echo", Realm: "r/echo", Kind: KindRealm}}, Clients: cs,
		})
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestBearerSchemeCaseInsensitiveAndBurstDefault(t *testing.T) {
	ts := newTestServer(t, newFakeChain(), nil, func(c *Config) { c.RateLimit = RateLimit{PerSecond: 0.5} })
	for i, auth := range []string{"bearer " + aliceToken, "BEARER  " + bobToken} {
		req, _ := http.NewRequest("POST", ts.srv.URL("echo"), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{"id":"x"}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", auth)
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d: %v %v", i, resp, err)
		}
		resp.Body.Close()
	}
}

// A late commit that leaves the task open is polled for the full watch
// time, not only the reconcile window.
func TestLateCommitOpenTaskStaysWatched(t *testing.T) {
	fc := newFakeChain()
	ts := newTestServer(t, fc, nil, func(c *Config) { c.WatchTTL = time.Hour })
	var lateID, lateCtx string
	fc.setSubmit(func(pkg, id, ctxID, input string) (string, string, error) {
		lateID, lateCtx = id, ctxID
		return "", "lost6", &chain.UnknownError{Hash: "lost6", Err: errors.New("timeout")}
	})
	c := ts.client(t, "echo", sdk.TransportProtocolJSONRPC)
	task := send(t, c, "input late")
	if task.Status.State != sdk.TaskStateFailed {
		t.Fatalf("state %s", task.Status.State)
	}
	fc.set("r/echo", lateID, withClient(realmJSON(lateID, lateCtx, "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED"), ts.alice.Key().String()))
	hub := ts.srv.agent("echo").b.hub
	deadline := time.Now().Add(3 * time.Second)
	for {
		w, ok := hub.watched()[task.ID]
		if ok && time.Until(w.until) > reconcileWindow {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("watch %+v %v", w, ok)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if s := getState(t, c, task.ID); s != sdk.TaskStateInputRequired {
		t.Fatalf("state %s", s)
	}
}

// Polling a task that stays open ends WatchTTL after its first watch, however
// often the poller refreshes it.
func TestWatchEndsAfterTTL(t *testing.T) {
	fc := newFakeChain()
	ts := newTestServer(t, fc, nil, func(c *Config) { c.WatchTTL = 300 * time.Millisecond })
	task := send(t, ts.client(t, "echo", sdk.TransportProtocolJSONRPC), "input forever")
	hub := ts.srv.agent("echo").b.hub
	if _, ok := hub.watched()[task.ID]; !ok {
		t.Fatal("open task not watched")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := hub.watched()[task.ID]; !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still watched: %+v", hub.watched()[task.ID])
		}
		time.Sleep(20 * time.Millisecond)
	}
	h := newHub(nil, nil, nil, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)))
	owner := &client{}
	h.watchFor("t", owner, time.Minute)
	limit := h.watched()["t"].limit
	for range 3 {
		h.watchFor("t", owner, 2*time.Hour)
	}
	if w := h.watched()["t"]; !w.until.Equal(limit) || !w.limit.Equal(limit) {
		t.Fatalf("watch %+v, limit %v", w, limit)
	}
}

type flakyFeed struct {
	mu    sync.Mutex
	calls int
	ch    chan events.Event
}

func (f *flakyFeed) Subscribe(ctx context.Context, pkg string, types []string) (<-chan events.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	switch f.calls {
	case 1:
		return nil, errors.New("rpc down")
	case 2:
		c := make(chan events.Event)
		close(c)
		return c, nil
	}
	return f.ch, nil
}

func TestApprovalsFeedResubscribes(t *testing.T) {
	feedBackoffMin, feedBackoffMax = time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { feedBackoffMin, feedBackoffMax = time.Second, 30*time.Second })
	ff := &flakyFeed{ch: make(chan events.Event)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv, err := New(ctx, newFakeChain(), ff, Config{
		BaseURL: "http://x", ChainID: "dev", Escrow: "r/approvals", Default: "approvals",
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Agents:  []AgentConfig{{Name: "approvals", Realm: "r/approvals", Kind: KindApprovals}},
		Clients: []ClientConfig{{Name: "alice", TokenHash: sha256.Sum256([]byte(aliceToken)), Signer: mustSigner(t)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Run(ctx)
	select {
	case ff.ch <- events.Event{Type: "ApprovalRequested", Attrs: map[string]string{"task": "x"}}:
	case <-time.After(5 * time.Second):
		t.Fatal("feed never resubscribed")
	}
}

func mustSigner(t *testing.T) chain.Signer {
	a, _ := testSigners(t)
	return a
}

func TestTCKMessageReply(t *testing.T) {
	fc := newFakeChain()
	ts := newTestServer(t, fc, nil)
	for _, tr := range []sdk.TransportProtocol{sdk.TransportProtocolJSONRPC, sdk.TransportProtocolHTTPJSON} {
		m := userMsg("hi")
		m.ID = "tck-message-response-" + string(tr)
		res, err := ts.client(t, "echo", tr).SendMessage(context.Background(), &sdk.SendMessageRequest{Message: m})
		if err != nil {
			t.Fatal(err)
		}
		msg, ok := res.(*sdk.Message)
		if !ok || msg.Role != sdk.MessageRoleAgent || len(msg.Parts) != 1 || msg.Parts[0].Text() != "Direct message response" || msg.TaskID != "" {
			t.Fatalf("%s: result %#v", tr, res)
		}
	}
	fc.mu.Lock()
	calls := fc.realms["r/echo"].calls
	fc.mu.Unlock()
	if len(calls) != 2 || calls[0] != "Reply" || calls[1] != "Reply" {
		t.Fatalf("calls %v", calls)
	}
}

type chanFeed struct{ ch chan events.Event }

func (f chanFeed) Subscribe(ctx context.Context, pkg string, types []string) (<-chan events.Event, error) {
	if pkg != "r/echo" || len(types) != 1 || types[0] != "TaskUpdated" {
		return make(chan events.Event), nil
	}
	return f.ch, nil
}

// A TaskUpdated event brings the cached task to the chain state without
// waiting for the poller.
func TestTaskEventApplied(t *testing.T) {
	fc := newFakeChain()
	feed := chanFeed{ch: make(chan events.Event)}
	alice, bob := testSigners(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv, err := New(ctx, fc, feed, Config{
		BaseURL: "http://x", ChainID: "dev", Escrow: "r/approvals", Default: "echo",
		PollInterval: time.Hour, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Agents: []AgentConfig{{Name: "echo", Realm: "r/echo", Kind: KindRealm}},
		Clients: []ClientConfig{
			{Name: "alice", TokenHash: sha256.Sum256([]byte(aliceToken)), Signer: alice},
			{Name: "bob", TokenHash: sha256.Sum256([]byte(bobToken)), Signer: bob},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Run(ctx)
	a := srv.agent("echo")
	key := alice.Key().String()
	open := withClient(realmJSON("t1", "c1", "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED"), key)
	fc.set("r/echo", "t1", open)
	owner := srv.clients.byKey[key]
	if _, err := a.b.hub.apply(withPrincipal(ctx, owner), mustParse(t, open), "r/echo", nil); err != nil {
		t.Fatal(err)
	}
	a.b.hub.watchFor("t1", owner, time.Hour)
	sub := a.b.hub.subscribe("t1")
	defer a.b.hub.unsubscribe("t1", sub)
	fc.set("r/echo", "t1", withClient(realmJSON("t1", "c1", "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED", "TASK_STATE_CANCELED"), key))
	attrs := func(client string) map[string]string {
		return map[string]string{"task": "t1", "state": "TASK_STATE_CANCELED", "context": "c1", "client": client}
	}
	// An event naming another client is ignored.
	feed.ch <- events.Event{Type: "TaskUpdated", TxHash: "h0", Attrs: attrs(bob.Key().String())}
	feed.ch <- events.Event{Type: "TaskUpdated", TxHash: "h1", Attrs: attrs(key)}
	select {
	case ev := <-sub.ch:
		if su, ok := ev.(*sdk.TaskStatusUpdateEvent); !ok || su.Status.State != sdk.TaskStateCanceled {
			t.Fatalf("event %#v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("event not applied")
	}
	st, err := a.b.hub.get(withPrincipal(ctx, owner), "t1")
	if err != nil || st.Task.Status.State != sdk.TaskStateCanceled {
		t.Fatalf("cached %v %v", st, err)
	}
	if _, ok := a.b.hub.watched()["t1"]; ok {
		t.Fatal("terminal task still watched")
	}
}

// A read older than the cache (taken before a newer one was applied) never
// rolls a task back, terminal or not.
func TestStaleReadIgnored(t *testing.T) {
	fc := newFakeChain()
	ts := newTestServer(t, fc, nil, func(c *Config) { c.PollInterval = time.Hour })
	a := ts.srv.agent("echo")
	key := ts.alice.Key().String()
	owner := ts.srv.clients.byKey[key]
	ctx := withPrincipal(context.Background(), owner)
	submitted := mustParse(t, withClient(realmJSON("t1", "c1", "", "TASK_STATE_SUBMITTED"), key))
	open := mustParse(t, withClient(realmJSON("t1", "c1", "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED"), key))
	canceled := mustParse(t, withClient(realmJSON("t1", "c1", "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED", "TASK_STATE_CANCELED"), key))
	if _, err := a.b.hub.apply(ctx, open, "r/echo", nil); err != nil {
		t.Fatal(err)
	}
	if task, err := a.b.hub.apply(ctx, submitted, "r/echo", nil); err != nil || task.Status.State != sdk.TaskStateInputRequired {
		t.Fatalf("open task rolled back: %v %v", task, err)
	}
	if _, err := a.b.hub.apply(ctx, canceled, "r/echo", nil); err != nil {
		t.Fatal(err)
	}
	task, err := a.b.hub.apply(ctx, open, "r/echo", nil)
	if err != nil || task.Status.State != sdk.TaskStateCanceled {
		t.Fatalf("terminal task replaced by stale read: %v %v", task, err)
	}
	st, err := a.b.hub.get(ctx, "t1")
	if err != nil || st.Task.Status.State != sdk.TaskStateCanceled || historyLen(st.Task) != 3 {
		t.Fatalf("cached %v %v", st, err)
	}
}

// readBackFails fails GetTaskStatus reads once on is set: the first fails of
// them, or all when fails < 0.
type readBackFails struct {
	*fakeChain
	on    atomic.Bool
	fails atomic.Int32
}

func (c *readBackFails) QEvalCall(ctx context.Context, pkg, fn string, args ...string) (string, error) {
	if fn == "GetTaskStatus" && c.on.Load() && (c.fails.Load() < 0 || c.fails.Add(-1) >= 0) {
		return "", errors.New("rpc reset")
	}
	return c.fakeChain.QEvalCall(ctx, pkg, fn, args...)
}

// A cancel whose tx succeeded is never reported as failed: a failed read-back
// is retried, and without any read-back the result's state is emitted.
func TestCancelReadBackFails(t *testing.T) {
	for name, fails := range map[string]int32{"retried": 2, "never": -1} {
		t.Run(name, func(t *testing.T) {
			fc := &readBackFails{fakeChain: newFakeChain()}
			ts := newTestServer(t, fc, nil)
			c := ts.client(t, "echo", sdk.TransportProtocolHTTPJSON)
			task := send(t, c, "input please")
			fc.fails.Store(fails)
			fc.on.Store(true)
			got, err := c.CancelTask(context.Background(), &sdk.CancelTaskRequest{ID: task.ID})
			if err != nil || got.Status.State != sdk.TaskStateCanceled {
				t.Fatalf("cancel: %v %v", got, err)
			}
			fc.on.Store(false)
			if s := getState(t, c, task.ID); s != sdk.TaskStateCanceled {
				t.Fatalf("GetTask %s", s)
			}
		})
	}
}

// cancelSeen closes seen once a CancelTask tx went through.
type cancelSeen struct {
	*readBackFails
	once sync.Once
	seen chan struct{}
}

func (c *cancelSeen) CallWith(ctx context.Context, s chain.Signer, o chain.TxOpts, pkg, fn string, args ...string) (string, string, error) {
	res, hash, err := c.readBackFails.CallWith(ctx, s, o, pkg, fn, args...)
	if fn == "CancelTask" {
		c.once.Do(func() { close(c.seen) })
	}
	return res, hash, err
}

// A cancel sent while the task's own execution has answered but not yet
// returned (a2a-go then resolves the cancel to that execution's result)
// still reports the CANCELED the chain has.
func TestCancelOverlapsExecutionEnd(t *testing.T) {
	for name, fails := range map[string]int32{"read": 0, "never": -1} {
		t.Run(name, func(t *testing.T) {
			fc := &cancelSeen{readBackFails: &readBackFails{fakeChain: newFakeChain()}, seen: make(chan struct{})}
			ts := newTestServer(t, fc, nil)
			release := make(chan struct{})
			hold := func(sdk.TaskID) { <-release }
			ts.srv.agent("echo").b.executeEnd.Store(&hold)
			c := ts.client(t, "echo", sdk.TransportProtocolHTTPJSON)
			task := send(t, c, "input please")
			ts.srv.agent("echo").b.executeEnd.Store(nil)
			fc.fails.Store(fails)
			fc.on.Store(true)
			go func() { <-fc.seen; close(release) }()
			got, err := c.CancelTask(context.Background(), &sdk.CancelTaskRequest{ID: task.ID})
			if err != nil || got.Status.State != sdk.TaskStateCanceled {
				t.Fatalf("cancel: %v %v", got, err)
			}
			fc.on.Store(false)
			if s := getState(t, c, task.ID); s != sdk.TaskStateCanceled {
				t.Fatalf("GetTask %s", s)
			}
		})
	}
}

// cancelLostOK applies CancelTask but loses its status-only result; the
// committed tx carries it.
type cancelLostOK struct{ *readBackFails }

func (c *cancelLostOK) CallWith(ctx context.Context, s chain.Signer, o chain.TxOpts, pkg, fn string, args ...string) (string, string, error) {
	res, _, err := c.fakeChain.CallWith(ctx, s, o, pkg, fn, args...)
	if fn != "CancelTask" || err != nil {
		return res, "tx", err
	}
	c.commit("lost5", &chain.TxStatus{Height: 9, Data: []byte("(" + strconv.Quote(res) + " string)\n\n")})
	return "", "lost5", &chain.UnknownError{Hash: "lost5", Err: errors.New("rpc reset")}
}

// resolve retries a status-only committed result whose read-back fails.
func TestUnknownOutcomeCancelStatusOnlyRetried(t *testing.T) {
	fc := &cancelLostOK{&readBackFails{fakeChain: newFakeChain()}}
	ts := newTestServer(t, fc, nil)
	c := ts.client(t, "echo", sdk.TransportProtocolHTTPJSON)
	task := send(t, c, "input please")
	fc.fails.Store(2)
	fc.on.Store(true)
	got, err := c.CancelTask(context.Background(), &sdk.CancelTaskRequest{ID: task.ID})
	if err != nil || got.Status.State != sdk.TaskStateCanceled {
		t.Fatalf("cancel: %v %v", got, err)
	}
	if fc.fails.Load() >= 0 {
		t.Fatalf("read-back retries left: %d", fc.fails.Load())
	}
}

const carolToken = "carol-token-0123456789"

// A managed client answers "no session yet" until bound, then signs with
// the bound session key; a rebind moves it to the new key.
func TestManagedClientBind(t *testing.T) {
	fc := newFakeChain()
	ts := newTestServer(t, fc, nil, func(c *Config) {
		c.Clients = append(c.Clients, ClientConfig{Name: "carol", TokenHash: sha256.Sum256([]byte(carolToken)), Managed: true})
	})
	c := ts.clientAs(t, "echo", sdk.TransportProtocolHTTPJSON, carolToken)
	_, err := c.SendMessage(context.Background(), &sdk.SendMessageRequest{Message: userMsg("hello")})
	if err == nil || !strings.Contains(err.Error(), "agent has no session yet: give it one in the Behalf app") {
		t.Fatalf("unbound: %v", err)
	}
	owner := ts.alice.Caller()
	if err := ts.srv.BindSigner("carol", ts.bob); err == nil {
		t.Fatal("plain key bound")
	}
	if err := ts.srv.BindSigner("carol", ts.bob.AsSession(owner)); err == nil || !strings.Contains(err.Error(), "same key") {
		t.Fatalf("bob's key bound to carol: %v", err)
	}
	if err := ts.srv.BindSigner("alice", ts.bob.AsSession(owner)); err == nil || !strings.Contains(err.Error(), "not a managed client") {
		t.Fatalf("static client rebound: %v", err)
	}
	k1 := fresh(t)
	if err := ts.srv.BindSigner("carol", k1.AsSession(owner)); err != nil {
		t.Fatal(err)
	}
	task := send(t, c, "hello")
	if g := task.Metadata["gno"].(map[string]any); g["client"] != k1.Key().String() {
		t.Fatalf("task client %v", g["client"])
	}
	k2 := fresh(t)
	if err := ts.srv.BindSigner("carol", k2.AsSession(owner)); err != nil {
		t.Fatal(err)
	}
	if ts.srv.clients.key(k1.Key().String()) != nil {
		t.Fatal("old key still maps to carol")
	}
	if _, err := c.GetTask(context.Background(), &sdk.GetTaskRequest{ID: task.ID}); err == nil {
		t.Fatal("the previous key's task is still carol's")
	}
	if g := send(t, c, "again").Metadata["gno"].(map[string]any); g["client"] != k2.Key().String() {
		t.Fatalf("task client %v", g["client"])
	}
}

// A managed client may hold one key per owner: BindKey adds a key (or
// replaces prev), SendAs and CancelAs sign with the key they name, and
// every key's tasks stay the client's.
func TestManagedClientKeys(t *testing.T) {
	ts := newTestServer(t, newFakeChain(), nil, func(c *Config) {
		c.Clients = append(c.Clients, ClientConfig{Name: "carol", TokenHash: sha256.Sum256([]byte(carolToken)), Managed: true})
	})
	ka, kb := fresh(t).AsSession(ts.alice.Caller()), fresh(t).AsSession(ts.bob.Caller())
	for _, k := range []chain.Signer{ka, kb} {
		if err := ts.srv.BindKey("carol", k, chain.Signer{}); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	ta, err := ts.srv.SendAs(ctx, "carol", ka.Key().String(), "echo", "hi")
	if err != nil {
		t.Fatal(err)
	}
	if g := ta.Metadata["gno"].(map[string]any); g["client"] != ka.Key().String() {
		t.Fatalf("task client %v", g["client"])
	}
	tb, err := ts.srv.SendAs(ctx, "carol", "", "echo", "hi")
	if err != nil {
		t.Fatal(err)
	}
	if g := tb.Metadata["gno"].(map[string]any); g["client"] != kb.Key().String() {
		t.Fatalf("default key: task client %v", g["client"])
	}
	if _, err := ts.srv.SendAs(ctx, "carol", fresh(t).Key().String(), "echo", "hi"); !errors.Is(err, ErrUnbound) {
		t.Fatalf("unknown key: %v", err)
	}
	ka2 := fresh(t).AsSession(ts.alice.Caller())
	if err := ts.srv.BindKey("carol", ka2, ka); err != nil {
		t.Fatal(err)
	}
	if ts.srv.clients.key(ka.Key().String()) != nil || ts.srv.clients.key(kb.Key().String()) == nil {
		t.Fatal("BindKey dropped the wrong key")
	}
	if err := ts.srv.CancelAs(ctx, "carol", ka.Key().String(), "echo", string(tb.ID)); !errors.Is(err, ErrUnbound) {
		t.Fatalf("cancel with a dropped key: %v", err)
	}
}

func fresh(t *testing.T) chain.Signer {
	t.Helper()
	e, _ := bip39.NewEntropy(256)
	m, _ := bip39.NewMnemonic(e)
	s, err := chain.MnemonicSigner(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Binds racing in-flight calls: each call signs with one whole signer.
func TestManagedClientBindConcurrent(t *testing.T) {
	ts := newTestServer(t, newFakeChain(), nil, func(c *Config) {
		c.Clients = append(c.Clients, ClientConfig{Name: "carol", TokenHash: sha256.Sum256([]byte(carolToken)), Managed: true})
	})
	owner := ts.alice.Caller()
	if err := ts.srv.BindSigner("carol", fresh(t).AsSession(owner)); err != nil {
		t.Fatal(err)
	}
	c := ts.clientAs(t, "echo", sdk.TransportProtocolHTTPJSON, carolToken)
	keys := []chain.Signer{fresh(t).AsSession(owner), fresh(t).AsSession(owner), fresh(t).AsSession(owner)}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			if err := ts.srv.BindSigner("carol", keys[i%len(keys)]); err != nil {
				t.Error(err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			res, err := c.SendMessage(context.Background(), &sdk.SendMessageRequest{Message: userMsg("hi")})
			if err != nil {
				t.Error(err)
				continue
			}
			if g := res.(*sdk.Task).Metadata["gno"].(map[string]any); g["client"] == "" {
				t.Errorf("task without a client: %v", g)
			}
		}
	}()
	wg.Wait()
}
