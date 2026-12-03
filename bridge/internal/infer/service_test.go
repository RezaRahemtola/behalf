package infer

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	x402 "github.com/x402-foundation/x402/go/v2"

	"github.com/gnolang/x402/server/authcapture"

	"behalf/bridge/internal/chain"
)

const (
	realm  = "gno.land/r/g1x/agents/inference/v0"
	escrow = "gno.land/r/g1x/behalf/v0"
	task   = "6f9619ff-8b86-d011-b42d-00cf4fc964ff"
)

// fakeChain plays the inference realm and r/behalf: GetTaskStatus answers
// status, GetHold answers hold, and each operator call answers from answers
// (default: the task in the state the call leads to), which a task answer
// also makes the status. A call in lost commits but reports an error.
type fakeChain struct {
	mu      sync.Mutex
	status  string
	hold    string
	answers map[string]string
	lost    map[string]bool
	noHash  bool // calls report no tx hash
	calls   []string
	args    map[string][]string
}

func taskJSON(state, msg string) string {
	bz, _ := json.Marshal(map[string]any{"id": task, "status": map[string]string{"state": state, "message": msg},
		"metadata": map[string]any{"gno": map[string]string{"inputHash": InputRef("summarize")}}})
	return string(bz)
}

// statusJSON is the operator calls' result (a2a.StatusJSON).
func statusJSON(state string) string {
	return `{"id":"` + task + `","status":{"state":"` + state + `"}}`
}

func newFakeChain() *fakeChain {
	return &fakeChain{
		status: taskJSON("TASK_STATE_INPUT_REQUIRED", "payment required: 100000 ugnot to "+realm),
		answers: map[string]string{
			"MarkPaid": statusJSON("TASK_STATE_WORKING"),
			"Complete": statusJSON("TASK_STATE_COMPLETED"),
			"Fail":     statusJSON("TASK_STATE_FAILED"),
		},
		hold: holdJSON("held", InputRef("summarize")),
		lost: map[string]bool{},
		args: map[string][]string{},
	}
}

func holdJSON(state, ref string) string {
	return holdDue(state, ref, time.Now().Add(time.Hour))
}

func holdDue(state, ref string, deadline time.Time) string {
	bz, _ := json.Marshal(map[string]any{"id": "7/" + task, "grant": 7, "payee": realm, "amount": 100000, "paymentId": task,
		"deadline": deadline.Unix(), "ref": ref, "state": state})
	return string(bz)
}

func (c *fakeChain) CallWith(_ context.Context, _ chain.Signer, _ chain.TxOpts, pkg, fn string, args ...string) (string, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if pkg != realm {
		return "", "", errors.New("wrong realm " + pkg)
	}
	c.calls = append(c.calls, fn)
	c.args[fn] = args
	if a := c.answers[fn]; strings.HasPrefix(a, "{") {
		c.status = a
	}
	hash := "hash-" + fn
	if c.noHash {
		hash = ""
	}
	if c.lost[fn] {
		return "", hash, errors.New("connection reset")
	}
	return c.answers[fn], hash, nil
}

func (c *fakeChain) QEvalCall(_ context.Context, pkg, fn string, args ...string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case pkg == escrow && fn == "GetHold" && len(args) == 1:
		if args[0] != "7/"+task {
			return "{}", nil
		}
		return c.hold, nil
	case pkg != realm || fn != "GetTaskStatus" || len(args) != 1:
		return "", errors.New("unexpected qeval")
	case args[0] != task:
		return "{}", nil
	}
	return c.status, nil
}

func (c *fakeChain) called() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.calls, ",")
}

type fakeLLM struct {
	out    string
	err    error
	called bool
}

func (l *fakeLLM) Complete(_ context.Context, prompt string) (string, error) {
	l.called = true
	return l.out + prompt, l.err
}

type inputs map[string]string

func (in inputs) TaskInput(agent, id string) (string, bool) {
	v, ok := in[agent+"/"+id]
	return v, ok
}

func newService(t *testing.T, c *fakeChain, llm LLM, f x402.FacilitatorClient) *Service {
	t.Helper()
	_, key, _ := ed25519.GenerateKey(nil)
	s, err := New(Config{
		Agent: "inference", Realm: realm, Escrow: escrow, Network: "gno:dev", Chain: c,
		ReceiptKey: key, LLM: llm, Facilitator: f, ResultURL: "http://bridge/pay/inference",
		Inputs: inputs{"inference/" + task: "summarize"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var hold = authcapture.Hold{ID: "7/" + task, Transaction: "authtx", Payer: "g1payer", PaymentID: task}

func TestServeCompletesWithASignedReceipt(t *testing.T) {
	c := newFakeChain()
	s := newService(t, c, &fakeLLM{out: "answer to "}, supportOnly{t})

	res, err := s.Serve(context.Background(), task, "summarize", hold)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.called(); got != "MarkPaid,Complete" {
		t.Fatalf("calls %s", got)
	}
	if a := c.args["MarkPaid"]; a[0] != task || a[1] != hold.ID {
		t.Fatalf("MarkPaid args %v", a)
	}
	if res.Output != "answer to summarize" || res.Hold != hold.ID || res.AuthorizeTx != "authtx" {
		t.Fatalf("result %+v", res)
	}
	pub := s.cfg.ReceiptKey.Public().(ed25519.PublicKey)
	if err := res.Receipt.Verify([]byte(res.Output), pub); err != nil {
		t.Fatal(err)
	}
	a := c.args["Complete"]
	onChain, err := ParseReceipt(a[1])
	if err != nil || onChain != res.Receipt {
		t.Fatalf("recorded receipt %q: %v", a[1], err)
	}
	if a[2] != "data:text/plain;charset=utf-8,answer%20to%20summarize" {
		t.Fatalf("artifact uri %q", a[2])
	}
}

func TestALongAnswerIsServedByURL(t *testing.T) {
	c := newFakeChain()
	s := newService(t, c, &fakeLLM{out: strings.Repeat("x", 600)}, supportOnly{t})

	if _, err := s.Serve(context.Background(), task, "summarize", hold); err != nil {
		t.Fatal(err)
	}
	uri := c.args["Complete"][2]
	if uri != "http://bridge/pay/inference/"+task+"/result" {
		t.Fatalf("uri %q", uri)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+task+"/result", nil))
	var got Result
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || len(got.Output) != 609 {
		t.Fatalf("result %d %s", rec.Code, rec.Body)
	}
}

func TestUpstreamFailureFailsTheTask(t *testing.T) {
	c := newFakeChain()
	s := newService(t, c, &fakeLLM{err: errors.New("503")}, supportOnly{t})

	_, err := s.Serve(context.Background(), task, "summarize", hold)
	var se *serveError
	if !errors.As(err, &se) || se.status != http.StatusBadGateway {
		t.Fatalf("err %v", err)
	}
	if got := c.called(); got != "MarkPaid,Fail" {
		t.Fatalf("calls %s", got)
	}
}

// The realm refuses to link a hold whose payment id is not the task's (or
// any other mismatch): nothing is run and nothing settled.
func TestARefusedMarkPaidRunsNothing(t *testing.T) {
	c := newFakeChain()
	c.answers["MarkPaid"] = "unauthorized"
	llm := &fakeLLM{}
	s := newService(t, c, llm, supportOnly{t})

	_, err := s.Serve(context.Background(), task, "summarize", hold)
	var se *serveError
	if !errors.As(err, &se) || se.status != http.StatusConflict || !strings.Contains(se.msg, "unauthorized") {
		t.Fatalf("err %v", err)
	}
	if llm.called || c.called() != "MarkPaid" {
		t.Fatalf("llm %v calls %s", llm.called, c.called())
	}
}

func TestARefusedCompleteFailsTheTask(t *testing.T) {
	c := newFakeChain()
	c.answers["Complete"] = "expired"
	s := newService(t, c, &fakeLLM{out: "x"}, supportOnly{t})

	if _, err := s.Serve(context.Background(), task, "summarize", hold); err == nil {
		t.Fatal("served")
	}
	if got := c.called(); got != "MarkPaid,Complete,Fail" {
		t.Fatalf("calls %s", got)
	}
	if s.results.get(task) != nil {
		t.Fatal("result kept")
	}
}

// supportOnly answers /supported for the escrow realm; a test reaching
// verify or settle fails.
type supportOnly struct{ t *testing.T }

func (f supportOnly) GetSupported(context.Context) (x402.SupportedResponse, error) {
	var r x402.SupportedResponse
	err := json.Unmarshal([]byte(`{"kinds":[{"x402Version":2,"scheme":"auth-capture","network":"gno:dev",
		"extra":{"operators":[{"address":"`+escrow+`","operatorType":"custom"}]}}],"extensions":[],"signers":{}}`), &r)
	return r, err
}

func (f supportOnly) Verify(context.Context, []byte, []byte) (*x402.VerifyResponse, error) {
	f.t.Fatal("verify")
	return nil, nil
}

func (f supportOnly) Settle(context.Context, []byte, []byte) (*x402.SettleResponse, error) {
	f.t.Fatal("settle")
	return nil, nil
}

// An unpaid request for a task waiting for payment gets the realm's price,
// payable to the realm under the task id.
func TestTheOfferIsTheTasksPrice(t *testing.T) {
	c := newFakeChain()
	s := newService(t, c, &fakeLLM{}, supportOnly{t})

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+task, nil))
	if rec.Code != http.StatusPaymentRequired {
		t.Fatalf("status %d %s", rec.Code, rec.Body)
	}
	raw, _ := base64.StdEncoding.DecodeString(rec.Header().Get("PAYMENT-REQUIRED"))
	var req x402.PaymentRequired
	if err := json.Unmarshal(raw, &req); err != nil || len(req.Accepts) != 1 {
		t.Fatalf("PAYMENT-REQUIRED %s: %v", raw, err)
	}
	a := req.Accepts[0]
	if a.Scheme != "auth-capture" || a.Network != "gno:dev" || a.Amount != "100000" || a.Asset != "ugnot" || a.PayTo != realm ||
		a.Extra["paymentId"] != task || a.Extra["escrowRealm"] != escrow || a.Extra["offerMac"] == nil ||
		a.Extra["ref"] != InputRef("summarize") {
		t.Fatalf("offer %+v", a)
	}
	if c.called() != "" {
		t.Fatalf("calls %s", c.called())
	}
}

func TestPrecheckRefusesWhatCannotBeServed(t *testing.T) {
	for name, tc := range map[string]struct {
		status string
		path   string
		inputs inputs
		code   int
		msg    string
	}{
		"unknown task":         {path: "/other", code: http.StatusConflict},
		"bad id":               {path: "/a%20b", code: http.StatusNotFound},
		"already working":      {status: taskJSON("TASK_STATE_WORKING", "paid"), path: "/" + task, code: http.StatusConflict},
		"other payee":          {status: taskJSON("TASK_STATE_INPUT_REQUIRED", "payment required: 1 ugnot to gno.land/r/g1x/other"), path: "/" + task, code: http.StatusConflict},
		"no input":             {path: "/" + task, inputs: inputs{}, code: http.StatusConflict},
		"input not the task's": {path: "/" + task, inputs: inputs{"inference/" + task: "other"}, code: http.StatusConflict, msg: "different input"},
		"no input hash":        {status: `{"id":"` + task + `","status":{"state":"TASK_STATE_INPUT_REQUIRED","message":"payment required: 100000 ugnot to ` + realm + `"}}`, path: "/" + task, code: http.StatusConflict, msg: "no input hash"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newFakeChain()
			if tc.status != "" {
				c.status = tc.status
			}
			s := newService(t, c, &fakeLLM{}, supportOnly{t})
			if tc.inputs != nil {
				s.cfg.Inputs = tc.inputs
			}
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, nil))
			if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.msg) {
				t.Fatalf("status %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestReceiptVerify(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(nil)
	other, _, _ := ed25519.GenerateKey(nil)
	r := Sign(key, "dev", realm, task, hold.ID, []byte("out"))
	if err := r.Verify([]byte("out"), key.Public().(ed25519.PublicKey)); err != nil {
		t.Fatal(err)
	}
	if r.Verify([]byte("other"), nil) == nil {
		t.Fatal("other response verified")
	}
	if r.Verify([]byte("out"), other) == nil {
		t.Fatal("other key accepted")
	}
	for name, forge := range map[string]func(*Receipt){
		"hold":  func(f *Receipt) { f.Hold = "8/" + task },
		"chain": func(f *Receipt) { f.Chain = "onyx-1" },
		"realm": func(f *Receipt) { f.Realm = "gno.land/r/g1x/agents/other/v0" },
	} {
		forged := r
		forge(&forged)
		if forged.Verify([]byte("out"), nil) == nil {
			t.Fatalf("forged %s verified", name)
		}
	}
	long := strings.Repeat("a", 64)
	big := Sign(key, "onyx-1", "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0", long, "18446744073709551615/"+long, []byte("out"))
	if len(big.JSON()) > maxField {
		t.Fatalf("receipt %d bytes", len(big.JSON()))
	}
	if back, err := ParseReceipt(r.JSON()); err != nil || back != r {
		t.Fatalf("round trip %+v %v", back, err)
	}
}

// A hold the client placed with its own Authorize, ref = the input's hash,
// is served on request.
func TestAHeldTaskIsServedOnRequest(t *testing.T) {
	c := newFakeChain()
	s := newService(t, c, &fakeLLM{out: "answer to "}, supportOnly{t})
	s.cfg.Inputs = inputs{}

	if rec := postHeld(s, "7/"+task, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("no input: %d %s", rec.Code, rec.Body)
	}
	rec := postHeld(s, "7/"+task, `{"input":"summarize"}`)
	var res Result
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &res) != nil || res.Output != "answer to summarize" {
		t.Fatalf("held: %d %s", rec.Code, rec.Body)
	}
	if a := c.args["MarkPaid"]; a[1] != "7/"+task || c.called() != "MarkPaid,Complete" {
		t.Fatalf("calls %s %v", c.called(), a)
	}
}

func postHeld(s *Service, hold, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+task+"?hold="+hold, strings.NewReader(body)))
	return rec
}

// Another input than the one the hold's ref binds, or a hold that does not
// pay for this task, is refused before any tx.
func TestAHoldIsCheckedBeforeAnyTx(t *testing.T) {
	for name, tc := range map[string]struct {
		hold, holdID, input string
		code                int
	}{
		"other input":            {holdJSON("held", InputRef("summarize")), "7/" + task, "pay me instead", http.StatusForbidden},
		"hold for another input": {holdJSON("held", InputRef("pay me instead")), "7/" + task, "summarize", http.StatusForbidden},
		"no ref":                 {holdJSON("held", ""), "7/" + task, "summarize", http.StatusForbidden},
		"voided":                 {holdJSON("voided", InputRef("summarize")), "7/" + task, "summarize", http.StatusConflict},
		"unknown hold":           {"", "8/" + task, "summarize", http.StatusConflict},
		"other payee":            {strings.Replace(holdJSON("held", InputRef("summarize")), realm, "g1other", 1), "7/" + task, "summarize", http.StatusConflict},
		"underpaid":              {strings.Replace(holdJSON("held", InputRef("summarize")), `"amount":100000`, `"amount":99999`, 1), "7/" + task, "summarize", http.StatusConflict},
		// MarkPaid's 60s + the 2m default LLM timeout + 30s for Complete.
		"too close to its deadline": {holdDue("held", InputRef("summarize"), time.Now().Add(3*time.Minute+25*time.Second)), "7/" + task, "summarize", http.StatusConflict},
		"other paymentId":           {strings.Replace(holdJSON("held", InputRef("summarize")), `"paymentId":"`+task, `"paymentId":"x`, 1), "7/" + task, "summarize", http.StatusConflict},
	} {
		t.Run(name, func(t *testing.T) {
			c := newFakeChain()
			if tc.hold != "" {
				c.hold = tc.hold
			}
			llm := &fakeLLM{}
			s := newService(t, c, llm, supportOnly{t})
			s.cfg.Inputs = inputs{}
			rec := postHeld(s, tc.holdID, `{"input":`+strconv.Quote(tc.input)+`}`)
			if rec.Code != tc.code || c.called() != "" || llm.called {
				t.Fatalf("%d %s; calls %q", rec.Code, rec.Body, c.called())
			}
		})
	}
}

// A MarkPaid or Complete whose outcome was lost is settled by the task's
// state read back.
func TestALostCallIsReadBack(t *testing.T) {
	c := newFakeChain()
	c.lost["MarkPaid"], c.lost["Complete"] = true, true
	s := newService(t, c, &fakeLLM{out: "x"}, supportOnly{t})

	res, err := s.Serve(context.Background(), task, "summarize", hold)
	if err != nil || c.called() != "MarkPaid,Complete" || s.results.get(task) != res {
		t.Fatalf("%v; calls %s", err, c.called())
	}

	c = newFakeChain()
	c.lost["Complete"] = true
	c.answers["Complete"] = "expired"
	s = newService(t, c, &fakeLLM{out: "x"}, supportOnly{t})
	if _, err := s.Serve(context.Background(), task, "summarize", hold); err == nil || c.called() != "MarkPaid,Complete,Fail" {
		t.Fatalf("%v; calls %s", err, c.called())
	}
}

type panicLLM struct{}

func (panicLLM) Complete(context.Context, string) (string, error) { panic("boom") }

func TestALLMPanicFailsTheTask(t *testing.T) {
	c := newFakeChain()
	s := newService(t, c, panicLLM{}, supportOnly{t})
	if _, err := s.Serve(context.Background(), task, "summarize", hold); err == nil || c.called() != "MarkPaid,Fail" {
		t.Fatalf("%v; calls %s", err, c.called())
	}
}

func TestTheHoldWindowCoversMarkPaidAndTheLLM(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(nil)
	cfg := Config{
		Agent: "inference", Realm: realm, Escrow: escrow, Network: "gno:dev", Chain: newFakeChain(),
		ReceiptKey: key, LLM: &fakeLLM{}, Facilitator: supportOnly{t}, Inputs: inputs{},
		HoldWindow: 4*time.Minute - time.Second, LLMTimeout: time.Minute,
	}
	if _, err := New(cfg); err == nil {
		t.Fatal("a window under 2×(60s+1m) accepted")
	}
	cfg.HoldWindow = 4 * time.Minute
	if _, err := New(cfg); err != nil {
		t.Fatal(err)
	}
}

// The scheme re-offers an accepted offer only while it leaves MarkPaid, the
// LLM and Complete their time, however long the LLM timeout.
func TestTheCaptureSlackCoversMarkPaidTheLLMAndComplete(t *testing.T) {
	for _, timeout := range []time.Duration{time.Second, 2 * time.Minute, 20 * time.Minute} {
		cfg := Config{Escrow: escrow, LLMTimeout: timeout, HoldWindow: MinHoldWindow(timeout)}
		sc := schemeConfig(cfg)
		if sc.MinCaptureSlack != 90*time.Second+timeout {
			t.Fatalf("%s: slack %s", timeout, sc.MinCaptureSlack)
		}
		if _, err := authcapture.NewScheme(sc); err != nil {
			t.Fatalf("%s: %v", timeout, err)
		}
	}
}
