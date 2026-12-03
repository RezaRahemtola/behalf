package mppgno_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gnolang/gno/gno.land/pkg/sdk/vm"
	"github.com/gnolang/gno/tm2/pkg/std"
	"github.com/tempoxyz/mpp-go/pkg/client"
	"github.com/tempoxyz/mpp-go/pkg/mpp"
	"github.com/tempoxyz/mpp-go/pkg/server"

	"behalf/bridge/internal/mppgno"
	"behalf/bridge/internal/mppgno/mppgnotest"
)

const (
	escrow = "gno.land/r/g1x/behalf/v0"
	payee  = "gno.land/r/g1x/agents/inference/v0"
	task   = "task-1"
	ref    = "aa11"
)

var secret = []byte("0123456789abcdef0123456789abcdef")

func charge() mppgno.Charge {
	return mppgno.Charge{
		Amount: "100000", Recipient: payee, ExternalID: task, ChainID: mppgnotest.ChainID,
		Escrow: escrow, PaymentID: task, Deadline: time.Now().Add(time.Hour).Unix(), Ref: ref,
	}
}

func newServer(t *testing.T, result string) (*mppgno.Server, *mppgnotest.Node) {
	t.Helper()
	n := &mppgnotest.Node{Result: result}
	s, err := mppgno.NewServer(mppgno.Config{Realm: "behalf", Secret: secret, Facilitator: mppgnotest.Facilitator(t, n, escrow)})
	if err != nil {
		t.Fatal(err)
	}
	return s, n
}

// challenge is the 402 the server answers an unpaid request with, parsed
// back from its WWW-Authenticate header as a client reads it.
func challenge(t *testing.T, s *mppgno.Server, c mppgno.Charge) *mpp.Challenge {
	t.Helper()
	res, err := s.Charge(context.Background(), "", c)
	if err != nil || !res.IsChallenge() {
		t.Fatalf("unpaid: %+v %v", res, err)
	}
	w := httptest.NewRecorder()
	server.WritePaymentResponse(w, nil, res.Challenge)
	if w.Code != http.StatusPaymentRequired {
		t.Fatalf("status %d", w.Code)
	}
	ch, err := mpp.ParseChallenge(w.Header().Get("WWW-Authenticate"))
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func authorization(t *testing.T, p *mppgno.Payer, ch *mpp.Challenge) string {
	t.Helper()
	cred, err := p.CreateCredential(context.Background(), ch)
	if err != nil {
		t.Fatal(err)
	}
	h, err := mpp.FormatCredential(cred)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestChargeRequestRoundTrips(t *testing.T) {
	c := charge()
	got, err := mppgno.ParseCharge(c.Request())
	if err != nil || got != c {
		t.Fatalf("%+v %v", got, err)
	}
	s, _ := newServer(t, "ok:7/"+task)
	ch := challenge(t, s, c)
	if ch.Method != "gno" || ch.Intent != "charge" || ch.Realm != "behalf" || ch.Expires == "" {
		t.Fatalf("challenge %+v", ch)
	}
	if got, err := mppgno.ParseCharge(ch.Request); err != nil || got != c {
		t.Fatalf("challenge request %+v %v", got, err)
	}
	if ch.Request["currency"] != "ugnot" || ch.Request["amount"] != "100000" || ch.Request["recipient"] != payee {
		t.Fatalf("request %v", ch.Request)
	}
	r := c.Requirements()
	if r.Scheme != "auth-capture" || r.Network != "gno:dev" || r.PayTo != payee || r.Amount != "100000" ||
		r.Extra["paymentId"] != task || r.Extra["ref"] != ref || r.Extra["captureDeadline"] != c.Deadline || r.Extra["escrowRealm"] != escrow {
		t.Fatalf("requirements %+v", r)
	}
	for _, bad := range []func(m map[string]any){
		func(m map[string]any) { m["currency"] = "usd" },
		func(m map[string]any) { m["amount"] = "01" },
		func(m map[string]any) { m["amount"] = 5 },
		func(m map[string]any) { delete(m, "methodDetails") },
		func(m map[string]any) { m["methodDetails"].(map[string]any)["captureDeadline"] = 5 },
		func(m map[string]any) { m["methodDetails"].(map[string]any)["paymentId"] = "" },
	} {
		m := c.Request()
		bad(m)
		if _, err := mppgno.ParseCharge(m); err == nil {
			t.Errorf("parsed %v", m)
		}
	}
}

func TestAPaidCredentialPlacesTheHold(t *testing.T) {
	s, n := newServer(t, "ok:7/"+task)
	c := charge()
	auth := authorization(t, mppgnotest.Payer(escrow, nil), challenge(t, s, c))
	res, err := s.Charge(context.Background(), auth, c)
	if err != nil || res.IsChallenge() {
		t.Fatalf("%+v %v", res, err)
	}
	h := mppgno.HoldOf(res.Receipt)
	if h.ID != "7/"+task || h.Transaction != "ABCDEF1" || h.Payer != mppgnotest.Caller().String() || n.Sent() != 1 {
		t.Fatalf("hold %+v sent %d", h, n.Sent())
	}
	hdr, err := mpp.FormatReceiptWithError(res.Receipt)
	if err != nil {
		t.Fatal(err)
	}
	back, err := mpp.ParseReceipt(hdr)
	if err != nil || back.Status != "success" || back.Method != "gno" || back.Reference != "7/"+task || back.ExternalID != task ||
		back.Extensions["authorizeTx"] != "ABCDEF1" {
		t.Fatalf("receipt %+v %v", back, err)
	}
}

// Every Authorize that does not carry the challenge's exact terms is refused
// before any transaction is sent.
func TestStaticRejects(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate func(*vm.MsgCall)
		reason string
	}{
		"ref":        {func(m *vm.MsgCall) { m.Args[5] = "bb22" }, "ref_mismatch"},
		"payee":      {func(m *vm.MsgCall) { m.Args[1] = "gno.land/r/g1x/thief" }, "recipient_mismatch"},
		"amount":     {func(m *vm.MsgCall) { m.Args[2] = "99999" }, "amount_mismatch"},
		"paymentId":  {func(m *vm.MsgCall) { m.Args[3] = "task-2" }, "payment_id_mismatch"},
		"deadline":   {func(m *vm.MsgCall) { m.Args[4] = "1" }, "capture_deadline_mismatch"},
		"function":   {func(m *vm.MsgCall) { m.Func = "Charge" }, "function_mismatch"},
		"realm":      {func(m *vm.MsgCall) { m.PkgPath = "gno.land/r/g1x/other" }, "operator_mismatch"},
		"send":       {func(m *vm.MsgCall) { m.Send = std.MustParseCoins("1ugnot") }, "send_not_empty"},
		"maxDeposit": {func(m *vm.MsgCall) { m.MaxDeposit = std.MustParseCoins("5000000ugnot") }, "max_deposit_out_of_range"},
		"noDeposit":  {func(m *vm.MsgCall) { m.MaxDeposit = nil }, "max_deposit_out_of_range"},
	} {
		t.Run(name, func(t *testing.T) {
			s, n := newServer(t, "ok:7/"+task)
			c := charge()
			_, err := s.Charge(context.Background(), authorization(t, mppgnotest.Payer(escrow, tc.mutate), challenge(t, s, c)), c)
			var pe *mpp.PaymentError
			if !errors.As(err, &pe) || pe.Type != mpp.ErrorTypeVerificationFailed || !strings.HasSuffix(pe.Details["reason"].(string), tc.reason) {
				t.Fatalf("err %v %+v", err, pe)
			}
			if n.Sent() != 0 {
				t.Fatalf("%d tx sent", n.Sent())
			}
		})
	}
}

// A credential is bound to the route's request: one for another task, price
// or payee, or an edited echo, is refused without reaching the facilitator.
func TestACredentialForOtherTermsIsRefused(t *testing.T) {
	s, n := newServer(t, "ok:7/"+task)
	c := charge()
	auth := authorization(t, mppgnotest.Payer(escrow, nil), challenge(t, s, c))
	for name, other := range map[string]func(*mppgno.Charge){
		"task":   func(c *mppgno.Charge) { c.PaymentID, c.ExternalID = "task-2", "task-2" },
		"amount": func(c *mppgno.Charge) { c.Amount = "200000" },
		"payee":  func(c *mppgno.Charge) { c.Recipient = "gno.land/r/g1x/other" },
		"ref":    func(c *mppgno.Charge) { c.Ref = "bb22" },
	} {
		oc := c
		other(&oc)
		res, err := s.Charge(context.Background(), auth, oc)
		var pe *mpp.PaymentError
		if !errors.As(err, &pe) || pe.Type != mpp.ErrorTypeInvalidChallenge || !res.IsChallenge() {
			t.Errorf("%s: %+v %v", name, res, err)
		}
	}
	ch := challenge(t, s, c)
	ch.Request["amount"] = "1"
	if _, err := s.Charge(context.Background(), authorization(t, mppgnotest.Payer(escrow, nil), ch), c); err == nil {
		t.Error("edited echo accepted")
	}
	if n.Sent() != 0 {
		t.Fatalf("%d tx sent", n.Sent())
	}
}

func TestAReplayedCredentialSettlesOnce(t *testing.T) {
	s, n := newServer(t, "ok:7/"+task)
	c := charge()
	auth := authorization(t, mppgnotest.Payer(escrow, nil), challenge(t, s, c))
	if _, err := s.Charge(context.Background(), auth, c); err != nil {
		t.Fatal(err)
	}
	res, err := s.Charge(context.Background(), auth, c)
	var pe *mpp.PaymentError
	if !errors.As(err, &pe) || pe.Type != mpp.ErrorTypeInvalidChallenge || !res.IsChallenge() || n.Sent() != 1 {
		t.Fatalf("replay: %+v %v sent %d", res, err, n.Sent())
	}
}

func TestAnApprovalRequestCarriesItsLink(t *testing.T) {
	s, n := newServer(t, "needs_approval:7."+task+".1")
	c := charge()
	_, err := s.Charge(context.Background(), authorization(t, mppgnotest.Payer(escrow, nil), challenge(t, s, c)), c)
	var pe *mpp.PaymentError
	if !errors.As(err, &pe) || pe.Type != mpp.ErrorTypePaymentActionRequired ||
		pe.Details["approvalUrl"] != mppgnotest.ApprovalURL+"/a/7/7."+task+".1" || !strings.Contains(pe.Hint, "/a/7/") {
		t.Fatalf("%v %+v", err, pe)
	}
	if n.Sent() != 1 {
		t.Fatalf("approval request not recorded: %d sent", n.Sent())
	}
}

func TestARealmRefusalNamesItsReason(t *testing.T) {
	s, _ := newServer(t, "payee_not_allowed")
	c := charge()
	_, err := s.Charge(context.Background(), authorization(t, mppgnotest.Payer(escrow, nil), challenge(t, s, c)), c)
	var pe *mpp.PaymentError
	if !errors.As(err, &pe) || pe.Details["escrowReason"] != "payee_not_allowed" {
		t.Fatalf("%v %+v", err, pe)
	}
}

func TestTheEchoedDeadlineIsKept(t *testing.T) {
	s, _ := newServer(t, "ok:7/"+task)
	now := time.Now()
	c := charge()
	c.Deadline = now.Add(30 * time.Minute).Unix()
	auth := authorization(t, mppgnotest.Payer(escrow, nil), challenge(t, s, c))
	if d := mppgno.Deadline(auth, now, time.Hour, 10*time.Minute); d != c.Deadline {
		t.Fatalf("deadline %d, want %d", d, c.Deadline)
	}
	fresh := now.Add(time.Hour).Unix()
	if d := mppgno.Deadline(auth, now, time.Hour, 40*time.Minute); d != fresh {
		t.Fatalf("too close: %d", d)
	}
	if d := mppgno.Deadline(auth, now, 20*time.Minute, time.Minute); d != now.Add(20*time.Minute).Unix() {
		t.Fatalf("beyond the window: %d", d)
	}
	if d := mppgno.Deadline("Bearer x", now, time.Hour, time.Minute); d != fresh {
		t.Fatalf("no credential: %d", d)
	}
}

func TestThePayerChecksTheChallenge(t *testing.T) {
	p := mppgnotest.Payer(escrow, nil)
	msg, err := p.Authorize(charge().Request())
	if err != nil || msg.Func != "Authorize" || msg.PkgPath != escrow || msg.Caller != mppgnotest.Caller() ||
		!reflect.DeepEqual(msg.Args[:4], []string{"7", payee, "100000", task}) || msg.Args[5] != ref || msg.MaxDeposit.String() != "500000ugnot" {
		t.Fatalf("%+v %v", msg, err)
	}
	p.MaxAmount, p.Payee = 100000, payee
	if _, err := p.Authorize(charge().Request()); err != nil {
		t.Fatalf("within the limits: %v", err)
	}
	p.MaxAmount = 50000
	for name, c := range map[string]func(*mppgno.Charge){
		"payee":    func(c *mppgno.Charge) { c.Amount, c.Recipient = "1", "gno.land/r/g1x/other" },
		"chain":    func(c *mppgno.Charge) { c.ChainID = "onyx-1" },
		"escrow":   func(c *mppgno.Charge) { c.Escrow = "gno.land/r/g1x/evil" },
		"deadline": func(c *mppgno.Charge) { c.Deadline = 1 },
		"amount":   func(c *mppgno.Charge) {},
	} {
		cc := charge()
		c(&cc)
		if _, err := p.Authorize(cc.Request()); err == nil {
			t.Errorf("%s: signed", name)
		}
	}
}

// The stock mpp-go client pays a gno charge through the Payer.
func TestTheMPPClientPays(t *testing.T) {
	s, _ := newServer(t, "ok:7/"+task)
	c := charge()
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := s.Charge(r.Context(), r.Header.Get("Authorization"), c)
		if err != nil || res.IsChallenge() {
			server.WritePaymentResponse(w, err, res.Challenge)
			return
		}
		hdr, _ := mpp.FormatReceiptWithError(res.Receipt)
		w.Header().Set("Payment-Receipt", hdr)
		w.Write([]byte("paid"))
	}))
	defer hs.Close()
	req, _ := http.NewRequest(http.MethodPost, hs.URL, nil)
	resp, err := client.New([]client.Method{mppgnotest.Payer(escrow, nil)}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	r, err := mpp.ParseReceipt(resp.Header.Get("Payment-Receipt"))
	if resp.StatusCode != http.StatusOK || err != nil || r.Reference != "7/"+task {
		t.Fatalf("%d %+v %v", resp.StatusCode, r, err)
	}
}
