//go:build e2e

package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/gnolang/gno/gno.land/pkg/sdk/vm"
	"github.com/tempoxyz/mpp-go/pkg/client"
	"github.com/tempoxyz/mpp-go/pkg/mpp"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/infer"
	"behalf/bridge/internal/mppgno"
)

// mppPayer is p as an MPP gno payer; mutate, when set, changes each
// Authorize before it is signed.
func (p payer) mppPayer(mutate func(*vm.MsgCall)) *mppgno.Payer {
	return &mppgno.Payer{
		Grant: p.gid, ChainID: "dev", Escrow: behalf, Caller: p.key.Caller(),
		Sign: func(_ context.Context, msg vm.MsgCall) ([]byte, error) {
			if mutate != nil {
				mutate(&msg)
			}
			return p.c.Sign(p.key, chain.TxOpts{GasFee: authorizeFee, GasWanted: authorizeGas}, msg)
		},
	}
}

type mppAnswer struct {
	status  int
	body    []byte
	receipt *mpp.Receipt
	problem map[string]any
}

func readMPP(t *testing.T, resp *http.Response) mppAnswer {
	t.Helper()
	defer resp.Body.Close()
	a := mppAnswer{status: resp.StatusCode}
	a.body, _ = io.ReadAll(resp.Body)
	if h := resp.Header.Get(mpp.HeaderPaymentReceipt); h != "" {
		r, err := mpp.ParseReceipt(h)
		if err != nil {
			t.Fatal(err)
		}
		a.receipt = r
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "application/problem+json") {
		json.Unmarshal(a.body, &a.problem)
	}
	return a
}

// payMPP pays url once with the stock mpp-go client.
func (p payer) payMPP(t *testing.T, ctx context.Context, url string, mutate func(*vm.MsgCall)) mppAnswer {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	resp, err := client.New([]client.Method{p.mppPayer(mutate)}, client.WithMaxRetries(1)).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return readMPP(t, resp)
}

// The task's payment request advertises MPP beside x402; the MPP charge
// places the hold, the service answers and captures, and the receipt names
// the hold and both transactions.
func TestMPPChargeCompletes(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 3*time.Minute)
	p := paidGrant(t, ctx, e, freshKey(t).Key().String(), "")
	b := startPaidBridge(t, e, one(p.key), fakeLLM(t).URL)
	c := b.client(t, "inference", sdk.TransportProtocolJSONRPC)
	task := sendText(t, ctx, c, "summarize over mpp")
	url := b.mppURL + "/" + string(task.ID)
	meta := task.Status.Message.Metadata
	mp, _ := meta["mpp.payment.required"].(map[string]any)
	if mp["resource"] != url || mp["method"] != "gno" || mp["amount"] != "100000" || meta["x402.payment.required"] == nil {
		t.Fatalf("metadata %v", meta)
	}

	before := p.spendUsed(t, ctx)
	a := p.payMPP(t, ctx, url, nil)
	var res infer.Result
	if a.status != http.StatusOK || json.Unmarshal(a.body, &res) != nil {
		t.Fatalf("paid: %d %s", a.status, a.body)
	}
	holdID := p.gid + "/" + string(task.ID)
	if res.Output != "answer: summarize over mpp" || res.Hold != holdID || res.CaptureTx == "" {
		t.Fatalf("result %+v", res)
	}
	if err := res.Receipt.Verify([]byte(res.Output), b.key.Public().(ed25519.PublicKey)); err != nil {
		t.Fatal(err)
	}
	r := a.receipt
	if r == nil || r.Status != "success" || r.Method != "gno" || r.Reference != holdID || r.ExternalID != string(task.ID) ||
		r.Extensions["authorizeTx"] != res.AuthorizeTx || r.Extensions["captureTx"] != res.CaptureTx ||
		r.Extensions["payer"] != p.key.Caller().String() || p.key.Caller() == p.key.Key() {
		t.Fatalf("receipt %+v", r)
	}
	if s := holdState(t, ctx, e, holdID); s != "captured" {
		t.Fatalf("hold %s", s)
	}
	waitFor(t, 20*time.Second, "A2A task COMPLETED", func() bool {
		got, err := c.GetTask(ctx, &sdk.GetTaskRequest{ID: task.ID})
		return err == nil && got.Status.State == sdk.TaskStateCompleted
	})
	t.Logf("MPP Authorize: session spent %dugnot", p.spendUsed(t, ctx)-before)
}

func TestMPPUpstreamFailureVoids(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 3*time.Minute)
	p := paidGrant(t, ctx, e, freshKey(t).Key().String(), "")
	b := startPaidBridge(t, e, one(p.key), fakeLLM(t).URL)
	c := b.client(t, "inference", sdk.TransportProtocolHTTPJSON)
	task := sendText(t, ctx, c, "upstream-down: over mpp")

	a := p.payMPP(t, ctx, b.mppURL+"/"+string(task.ID), nil)
	if a.status != http.StatusBadGateway || a.receipt != nil {
		t.Fatalf("paid: %d %s", a.status, a.body)
	}
	if s := holdState(t, ctx, e, p.gid+"/"+string(task.ID)); s != "voided" {
		t.Fatalf("hold %s", s)
	}
	if held, spent := grantField(t, ctx, e, p.gid, "held"), grantField(t, ctx, e, p.gid, "spent"); held != 0 || spent != 0 {
		t.Fatalf("held %d spent %d after void", held, spent)
	}
	if s := taskState(t, ctx, e, string(task.ID)); s != "TASK_STATE_FAILED" {
		t.Fatalf("task %s", s)
	}
}

// The same credential sent twice is served once; a credential whose
// Authorize carries another ref is refused before any transaction.
func TestMPPReplayAndForeignTermsAreRefused(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 3*time.Minute)
	p := paidGrant(t, ctx, e, freshKey(t).Key().String(), "")
	b := startPaidBridge(t, e, one(p.key), fakeLLM(t).URL)
	c := b.client(t, "inference", sdk.TransportProtocolJSONRPC)
	task := sendText(t, ctx, c, "summarize once")
	url := b.mppURL + "/" + string(task.ID)
	holdID := p.gid + "/" + string(task.ID)

	before := p.spendUsed(t, ctx)
	a := p.payMPP(t, ctx, url, func(m *vm.MsgCall) { m.Args[5] = infer.InputRef("another input") })
	if a.status != http.StatusPaymentRequired || a.problem["type"] != string(mpp.ErrorTypeVerificationFailed) {
		t.Fatalf("foreign ref: %d %s", a.status, a.body)
	}
	if s := holdState(t, ctx, e, holdID); s != "" || p.spendUsed(t, ctx) != before || taskState(t, ctx, e, string(task.ID)) != "TASK_STATE_INPUT_REQUIRED" {
		t.Fatalf("foreign ref sent a tx: hold %q", s)
	}

	resp, err := http.Post(url, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	ch, err := mpp.ParseChallenge(resp.Header.Get("WWW-Authenticate"))
	if err != nil {
		t.Fatal(err)
	}
	cred, err := p.mppPayer(nil).CreateCredential(ctx, ch)
	if err != nil {
		t.Fatal(err)
	}
	auth, _ := mpp.FormatCredential(cred)
	send := func() mppAnswer {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
		req.Header.Set("Authorization", auth)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return readMPP(t, resp)
	}
	if a := send(); a.status != http.StatusOK || a.receipt == nil {
		t.Fatalf("first: %d %s", a.status, a.body)
	}
	spent := p.spendUsed(t, ctx)
	if a := send(); a.status != http.StatusConflict || a.receipt != nil {
		t.Fatalf("replay: %d %s", a.status, a.body)
	}
	if s := holdState(t, ctx, e, holdID); s != "captured" || p.spendUsed(t, ctx) != spent || grantField(t, ctx, e, p.gid, "spent") != 100000 {
		t.Fatalf("after replay: hold %s", s)
	}
}

// An MPP charge above approve_above answers with the approval link; once
// approved, a fresh challenge paid places the hold and is served.
func TestMPPApprovalRoundTrip(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 3*time.Minute)
	approver := fundedAccount(t, ctx, e, 5_000_000)
	p := paidGrant(t, ctx, e, approver.Caller().String(), ";approve_above=50000")
	b := startPaidBridge(t, e, one(p.key), fakeLLM(t).URL)
	c := b.client(t, "inference", sdk.TransportProtocolJSONRPC)
	task := sendText(t, ctx, c, "summarize after mpp approval")
	url := b.mppURL + "/" + string(task.ID)

	a := p.payMPP(t, ctx, url, nil)
	d, _ := a.problem["details"].(map[string]any)
	approval, _ := d["approvalTask"].(string)
	if a.status != http.StatusPaymentRequired || a.problem["type"] != string(mpp.ErrorTypePaymentActionRequired) ||
		!strings.HasPrefix(approval, p.gid+"."+string(task.ID)+".") || d["approvalUrl"] != approvalOrigin()+"/a/"+p.gid+"/"+approval {
		t.Fatalf("first payment: %d %s", a.status, a.body)
	}
	if r, _, err := e.c.Call(ctx, approver.Signer, behalf, "Approve", approval); err != nil || r != "ok" {
		t.Fatalf("Approve %q, %v", r, err)
	}
	if a := p.payMPP(t, ctx, url, nil); a.status != http.StatusOK || a.receipt == nil {
		t.Fatalf("retry: %d %s", a.status, a.body)
	}
	if s := holdState(t, ctx, e, p.gid+"/"+string(task.ID)); s != "captured" {
		t.Fatalf("hold %s", s)
	}
}
