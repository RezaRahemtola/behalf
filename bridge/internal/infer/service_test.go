package infer

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	x402 "github.com/x402-foundation/x402/go/v2"

	"github.com/gnolang/x402/server/authcapture"

	"behalf/bridge/internal/chain"
)

const (
	realm  = "gno.land/r/g1x/agents/inference/v0"
	escrow = "gno.land/r/g1x/behalf/v0"
	task   = "6f9619ff-8b86-d011-b42d-00cf4fc964ff"
)

// fakeChain plays the inference realm: GetTaskStatus answers status, and
// each operator call answers from answers (default: the task in the state
// the call leads to).
type fakeChain struct {
	mu      sync.Mutex
	status  string
	answers map[string]string
	calls   []string
	args    map[string][]string
}

func taskJSON(state, msg string) string {
	bz, _ := json.Marshal(map[string]any{"id": task, "status": map[string]string{"state": state, "message": msg}})
	return string(bz)
}

func newFakeChain() *fakeChain {
	return &fakeChain{
		status: taskJSON("TASK_STATE_INPUT_REQUIRED", "payment required: 100000 ugnot to "+realm),
		answers: map[string]string{
			"MarkPaid": taskJSON("TASK_STATE_WORKING", "paid"),
			"Complete": taskJSON("TASK_STATE_COMPLETED", "done"),
			"Fail":     taskJSON("TASK_STATE_FAILED", "upstream failure"),
		},
		args: map[string][]string{},
	}
}

func (c *fakeChain) CallWith(_ context.Context, _ chain.Signer, _ chain.TxOpts, pkg, fn string, args ...string) (string, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if pkg != realm {
		return "", "", errors.New("wrong realm " + pkg)
	}
	c.calls = append(c.calls, fn)
	c.args[fn] = args
	return c.answers[fn], "hash-" + fn, nil
}

func (c *fakeChain) QEvalCall(_ context.Context, pkg, fn string, args ...string) (string, error) {
	if pkg != realm || fn != "GetTaskStatus" || len(args) != 1 {
		return "", errors.New("unexpected qeval")
	}
	if args[0] != task {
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
	if a[2] != "data:text/plain,answer to summarize" {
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
		a.Extra["paymentId"] != task || a.Extra["escrowRealm"] != escrow || a.Extra["offerMac"] == nil {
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
	}{
		"unknown task":    {path: "/other", code: http.StatusConflict},
		"bad id":          {path: "/a%20b", code: http.StatusNotFound},
		"already working": {status: taskJSON("TASK_STATE_WORKING", "paid"), path: "/" + task, code: http.StatusConflict},
		"other payee":     {status: taskJSON("TASK_STATE_INPUT_REQUIRED", "payment required: 1 ugnot to gno.land/r/g1x/other"), path: "/" + task, code: http.StatusConflict},
		"no input":        {path: "/" + task, inputs: inputs{}, code: http.StatusConflict},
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
			if rec.Code != tc.code {
				t.Fatalf("status %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestReceiptVerify(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(nil)
	other, _, _ := ed25519.GenerateKey(nil)
	r := Sign(key, task, hold.ID, []byte("out"))
	if err := r.Verify([]byte("out"), key.Public().(ed25519.PublicKey)); err != nil {
		t.Fatal(err)
	}
	if r.Verify([]byte("other"), nil) == nil {
		t.Fatal("other response verified")
	}
	if r.Verify([]byte("out"), other) == nil {
		t.Fatal("other key accepted")
	}
	forged := r
	forged.Hold = "8/" + task
	if forged.Verify([]byte("out"), nil) == nil {
		t.Fatal("forged hold verified")
	}
	if len(r.JSON()) > maxField {
		t.Fatalf("receipt %d bytes", len(r.JSON()))
	}
	if back, err := ParseReceipt(r.JSON()); err != nil || back != r {
		t.Fatalf("round trip %+v %v", back, err)
	}
}

// A hold the client placed with its own Authorize is served on request:
// MarkPaid decides whether it pays for the task.
func TestAHeldTaskIsServedOnRequest(t *testing.T) {
	c := newFakeChain()
	s := newService(t, c, &fakeLLM{out: "answer to "}, supportOnly{t})
	s.cfg.Inputs = inputs{}

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+task+"?hold=7/"+task, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("no input: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+task+"?hold=7/"+task, strings.NewReader(`{"input":"from the body"}`)))
	var res Result
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &res) != nil || res.Output != "answer to from the body" {
		t.Fatalf("held: %d %s", rec.Code, rec.Body)
	}
	if a := c.args["MarkPaid"]; a[1] != "7/"+task || c.called() != "MarkPaid,Complete" {
		t.Fatalf("calls %s %v", c.called(), a)
	}

	c.answers["MarkPaid"] = "unauthorized"
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+task+"?hold=7/other", strings.NewReader(`{"input":"x"}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("foreign hold: %d %s", rec.Code, rec.Body)
	}
}
