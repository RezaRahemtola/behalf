package infer

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gnolang/gno/gno.land/pkg/sdk/vm"
	"github.com/tempoxyz/mpp-go/pkg/client"
	"github.com/tempoxyz/mpp-go/pkg/mpp"
	x402 "github.com/x402-foundation/x402/go/v2"

	"behalf/bridge/internal/mppgno"
	"behalf/bridge/internal/mppgno/mppgnotest"
)

// mppService is a service whose facilitator is the fork's, on a scripted
// chain whose Authorize answers result.
func mppService(t *testing.T, c *fakeChain, llm LLM, result string) (*httptest.Server, *mppgnotest.Node) {
	t.Helper()
	n := &mppgnotest.Node{Result: result}
	s := newService(t, c, llm, mppgnotest.Facilitator(t, n, escrow))
	hs := httptest.NewServer(s.MPPHandler())
	t.Cleanup(hs.Close)
	return hs, n
}

type mppAnswer struct {
	status  int
	body    []byte
	receipt *mpp.Receipt
	problem map[string]any
}

// payMPP pays url with the stock mpp-go client and a gno Payer, once: a
// refused credential is not sent again.
func payMPP(t *testing.T, url string, mutate func(*vm.MsgCall)) mppAnswer {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, nil)
	resp, err := client.New([]client.Method{mppgnotest.Payer(escrow, mutate)}, client.WithMaxRetries(1)).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return answer(t, resp)
}

func answer(t *testing.T, resp *http.Response) mppAnswer {
	t.Helper()
	defer resp.Body.Close()
	a := mppAnswer{status: resp.StatusCode}
	a.body, _ = io.ReadAll(resp.Body)
	if h := resp.Header.Get("Payment-Receipt"); h != "" {
		r, err := mpp.ParseReceipt(h)
		if err != nil {
			t.Fatal(err)
		}
		a.receipt = r
	}
	if resp.Header.Get("Content-Type") == "application/problem+json" {
		json.Unmarshal(a.body, &a.problem)
	}
	return a
}

func TestTheMPPChallengeIsTheTasksPrice(t *testing.T) {
	c := newFakeChain()
	hs, _ := mppService(t, c, &fakeLLM{}, "ok:7/"+task)
	resp, err := http.Post(hs.URL+"/"+task, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	ch, err := mpp.ParseChallenge(resp.Header.Get("WWW-Authenticate"))
	if resp.StatusCode != http.StatusPaymentRequired || err != nil {
		t.Fatalf("%d %v", resp.StatusCode, err)
	}
	got, err := mppgno.ParseCharge(ch.Request)
	if err != nil || got.Amount != "100000" || got.Recipient != realm || got.PaymentID != task || got.ExternalID != task ||
		got.Escrow != escrow || got.ChainID != "dev" || got.Ref != InputRef("summarize") {
		t.Fatalf("charge %+v %v", got, err)
	}
	if c.called() != "" {
		t.Fatalf("calls %s", c.called())
	}
}

func TestAnMPPChargeIsServedAndCaptured(t *testing.T) {
	c := newFakeChain()
	hs, n := mppService(t, c, &fakeLLM{out: "answer to "}, "ok:7/"+task)
	a := payMPP(t, hs.URL+"/"+task, nil)
	var res Result
	if a.status != http.StatusOK || json.Unmarshal(a.body, &res) != nil {
		t.Fatalf("%d %s", a.status, a.body)
	}
	if res.Output != "answer to summarize" || res.Hold != "7/"+task || res.AuthorizeTx != "ABCDEF1" || c.called() != "MarkPaid,Complete" || n.Sent() != 1 {
		t.Fatalf("result %+v calls %s", res, c.called())
	}
	r := a.receipt
	if r == nil || r.Method != "gno" || r.Reference != "7/"+task || r.ExternalID != task || r.Extensions["authorizeTx"] != "ABCDEF1" ||
		r.Extensions["captureTx"] != res.CaptureTx || res.CaptureTx == "" {
		t.Fatalf("receipt %+v", r)
	}
}

// challengeOf is the challenge url answers while the task waits for payment.
func challengeOf(t *testing.T, url string, c *fakeChain) *mpp.Challenge {
	t.Helper()
	c.mu.Lock()
	saved := c.status
	c.status = taskJSON("TASK_STATE_INPUT_REQUIRED", "payment required: 100000 ugnot to "+realm)
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.status = saved; c.mu.Unlock() }()
	resp, err := http.Post(url, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	ch, err := mpp.ParseChallenge(resp.Header.Get("WWW-Authenticate"))
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

// A credential replayed after its task was served settles nothing and runs
// nothing.
func TestAReplayedMPPCredentialIsServedOnce(t *testing.T) {
	c := newFakeChain()
	hs, n := mppService(t, c, &fakeLLM{}, "ok:7/"+task)
	url := hs.URL + "/" + task
	cred, err := mppgnotest.Payer(escrow, nil).CreateCredential(t.Context(), challengeOf(t, url, c))
	if err != nil {
		t.Fatal(err)
	}
	auth, _ := mpp.FormatCredential(cred)
	send := func() mppAnswer {
		req, _ := http.NewRequest(http.MethodPost, url, nil)
		req.Header.Set("Authorization", auth)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return answer(t, resp)
	}
	if a := send(); a.status != http.StatusOK {
		t.Fatalf("first: %d %s", a.status, a.body)
	}
	if a := send(); a.status != http.StatusConflict || a.receipt != nil {
		t.Fatalf("replay: %d %s", a.status, a.body)
	}
	if c.called() != "MarkPaid,Complete" || n.Sent() != 1 {
		t.Fatalf("calls %s sent %d", c.called(), n.Sent())
	}
	// Replayed while the task still waits (the service lost the first
	// answer): the facilitator refuses it as already settled.
	c.mu.Lock()
	c.status = taskJSON("TASK_STATE_INPUT_REQUIRED", "payment required: 100000 ugnot to "+realm)
	c.mu.Unlock()
	if a := send(); a.status != http.StatusPaymentRequired || a.problem["type"] != string(mpp.ErrorTypeInvalidChallenge) {
		t.Fatalf("replay while waiting: %d %s", a.status, a.body)
	}
	if c.called() != "MarkPaid,Complete" || n.Sent() != 1 {
		t.Fatalf("calls %s sent %d", c.called(), n.Sent())
	}
}

// A capture whose tx hash is unknown (Complete read back) leaves captureTx
// out of the receipt.
func TestAnUnknownCaptureTxIsLeftOut(t *testing.T) {
	c := newFakeChain()
	c.noHash = true
	c.lost["Complete"] = true
	hs, _ := mppService(t, c, &fakeLLM{out: "answer to "}, "ok:7/"+task)
	a := payMPP(t, hs.URL+"/"+task, nil)
	if a.status != http.StatusOK || a.receipt == nil || a.receipt.Reference != "7/"+task {
		t.Fatalf("%d %s", a.status, a.body)
	}
	if _, ok := a.receipt.Extensions["captureTx"]; ok {
		t.Fatalf("receipt %+v", a.receipt.Extensions)
	}
}

func TestAnMPPUpstreamFailureVoids(t *testing.T) {
	c := newFakeChain()
	hs, _ := mppService(t, c, &fakeLLM{err: errors.New("503")}, "ok:7/"+task)
	a := payMPP(t, hs.URL+"/"+task, nil)
	if a.status != http.StatusBadGateway || a.receipt != nil || c.called() != "MarkPaid,Fail" {
		t.Fatalf("%d %s calls %s", a.status, a.body, c.called())
	}
}

// An Authorize for other terms is refused before any operator or payer tx.
func TestAnMPPCredentialForOtherTermsSendsNothing(t *testing.T) {
	for name, mutate := range map[string]func(*vm.MsgCall){
		"ref":       func(m *vm.MsgCall) { m.Args[5] = InputRef("other input") },
		"payee":     func(m *vm.MsgCall) { m.Args[1] = "gno.land/r/g1x/thief" },
		"amount":    func(m *vm.MsgCall) { m.Args[2] = "1" },
		"paymentId": func(m *vm.MsgCall) { m.Args[3] = "other-task" },
	} {
		t.Run(name, func(t *testing.T) {
			c := newFakeChain()
			hs, n := mppService(t, c, &fakeLLM{}, "ok:7/"+task)
			a := payMPP(t, hs.URL+"/"+task, mutate)
			if a.status != http.StatusPaymentRequired || a.problem["type"] != string(mpp.ErrorTypeVerificationFailed) || c.called() != "" || n.Sent() != 0 {
				t.Fatalf("%d %s calls %s sent %d", a.status, a.body, c.called(), n.Sent())
			}
		})
	}
}

func TestAnMPPApprovalRequestNamesItsLink(t *testing.T) {
	c := newFakeChain()
	hs, _ := mppService(t, c, &fakeLLM{}, "needs_approval:7."+task+".1")
	a := payMPP(t, hs.URL+"/"+task, nil)
	d, _ := a.problem["details"].(map[string]any)
	if a.status != http.StatusPaymentRequired || a.problem["type"] != string(mpp.ErrorTypePaymentActionRequired) ||
		d["approvalUrl"] != mppgnotest.ApprovalURL+"/a/7/7."+task+".1" || c.called() != "" {
		t.Fatalf("%d %s calls %s", a.status, a.body, c.called())
	}
}

func TestMPPPrecheckRefusesWhatCannotBeServed(t *testing.T) {
	c := newFakeChain()
	c.status = taskJSON("TASK_STATE_COMPLETED", "done")
	hs, _ := mppService(t, c, &fakeLLM{}, "ok:7/"+task)
	resp, err := http.Post(hs.URL+"/"+task, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || resp.Header.Get("WWW-Authenticate") != "" {
		t.Fatalf("%d", resp.StatusCode)
	}
	resp, _ = http.Post(hs.URL+"/unknown-task", "application/json", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("unknown: %d", resp.StatusCode)
	}
}

// supportVaries answers /supported from extra, or fails while down.
type supportVaries struct {
	supportOnly
	mu    *sync.Mutex
	down  *bool
	extra string
}

func (f supportVaries) GetSupported(context.Context) (x402.SupportedResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if *f.down {
		return x402.SupportedResponse{}, errors.New("connection refused")
	}
	var r x402.SupportedResponse
	err := json.Unmarshal([]byte(`{"kinds":[{"x402Version":2,"scheme":"auth-capture","network":"gno:dev","extra":`+f.extra+`}],"extensions":[],"signers":{}}`), &r)
	return r, err
}

func TestTheFacilitatorMustAdmitTheEscrowRealm(t *testing.T) {
	down := false
	f := supportVaries{supportOnly{t}, &sync.Mutex{}, &down, `{"operators":[{"address":"gno.land/r/g1x/other","operatorType":"custom"}]}`}
	_, key, _ := ed25519.GenerateKey(nil)
	_, err := New(Config{
		Agent: "inference", Realm: realm, Escrow: escrow, Network: "gno:dev", Chain: newFakeChain(),
		ReceiptKey: key, LLM: &fakeLLM{}, Facilitator: f, Inputs: inputs{},
	})
	if err == nil || !strings.Contains(err.Error(), "does not admit") {
		t.Fatalf("New: %v", err)
	}
}

// A facilitator down at start is asked again per MPP request; until it
// answers, no challenge is issued.
func TestAnUnreachableFacilitatorIsAskedAgain(t *testing.T) {
	down := true
	mu := &sync.Mutex{}
	f := supportVaries{supportOnly{t}, mu, &down, `{"operators":[{"address":"` + escrow + `","operatorType":"custom"}]}`}
	s := newService(t, newFakeChain(), &fakeLLM{}, f)
	post := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.MPPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+task, nil))
		return rec
	}
	if rec := post(); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("down: %d %s", rec.Code, rec.Body)
	}
	mu.Lock()
	down = false
	mu.Unlock()
	if rec := post(); rec.Code != http.StatusPaymentRequired || rec.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("up: %d %s", rec.Code, rec.Body)
	}
}
