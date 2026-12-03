package inference

import (
	"chain"
	"chain/banker"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
	"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0"
	behalf "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
)

const behalfPath = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"

var (
	owner  = testutils.TestAddress("inf-owner")
	bot    = testutils.TestAddress("inf-bot")
	client = testutils.TestAddress("inf-client")
)

func has(t *testing.T, s, sub string) {
	t.Helper()
	uassert.True(t, strings.Contains(s, sub), s)
}

func bal(a address) int64 { return banker.NewReadonlyBanker().GetCoin(a, "ugnot") }

// Tests have no origin caller at init, so the operator is set directly. SetRealm
// only applies in the frame that calls it, so tests inline it.
var opAddr = testutils.TestAddress("inf-op")

// inputRef is the ref a hold paying for a submit()ted task carries.
func inputRef(input string) string {
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}

// holdFor opens a funded grant allowing the inference realm and authorizes a
// hold of amt to payee, its ref the hash of submit's input.
func holdFor(cur realm, t *testing.T, payee string, amt int64, pid string, ttl int64) string {
	t.Helper()
	return holdWithRef(cur, t, payee, amt, pid, ttl, inputRef("hello"))
}

func holdWithRef(cur realm, t *testing.T, payee string, amt int64, pid string, ttl int64, ref string) string {
	t.Helper()
	baddr := chain.PackageAddress(behalfPath)
	testing.SetRealm(testing.NewUserRealm(owner))
	testing.SetOriginSend(chain.Coins{{"ugnot", 1000000}})
	testing.IssueCoins(baddr, chain.Coins{{"ugnot", 1000000}})
	gid := behalf.OpenGrant(cross(cur), bot, "account", "budget=1000000;payees="+path+",gno.land/r/test/other", "", 0)
	testing.SetRealm(testing.NewUserRealm(bot))
	r := behalf.Authorize(cross(cur), gid, payee, amt, pid, time.Now().Unix()+ttl, ref)
	if !strings.HasPrefix(r, "ok:") {
		t.Fatalf("authorize: %s", r)
	}
	return r[3:]
}

func submit(cur realm, id string) string {
	testing.SetRealm(testing.NewUserRealm(client))
	return SubmitTask(cross(cur), id, "infer", "ctx", "hello")
}

func TestSubmitAndCancel(cur realm, t *testing.T) {
	r := submit(cur, "s1")
	has(t, r, "TASK_STATE_INPUT_REQUIRED")
	has(t, r, "payment required: 100000 ugnot to "+path)
	has(t, r, `"contextId":"ctx"`)
	has(t, r, `"inputHash":"`+inputRef("hello")+`"`)
	uassert.Equal(t, "bad_request", SubmitTask(cross(cur), "s1", "infer", "", "x"))
	uassert.Equal(t, "bad_request", SubmitTask(cross(cur), "s2", "other", "", "x"))
	uassert.Equal(t, "bad_request", SubmitTask(cross(cur), "bad id", "infer", "", "x"))
	uassert.Equal(t, "bad_request", SubmitTask(cross(cur), strings.Repeat("a", 65), "infer", "", "x"))
	uassert.Equal(t, "bad_request", SubmitTask(cross(cur), "s2", "infer", "", strings.Repeat("x", 1025)))
	uassert.Equal(t, "bad_request", SubmitTask(cross(cur), "s2", "infer", "", ""))
	testing.SetRealm(testing.NewUserRealm(owner))
	uassert.Equal(t, "unauthorized", CancelTask(cross(cur), "s1"))
	uassert.Equal(t, "not_found", CancelTask(cross(cur), "nope"))
	testing.SetRealm(testing.NewUserRealm(client))
	has(t, CancelTask(cross(cur), "s1"), "TASK_STATE_CANCELED")
	uassert.Equal(t, "bad_state", CancelTask(cross(cur), "s1"))
	has(t, AgentCard(), `"id":"infer"`)
	has(t, agents.Stats(path), `"registered":true`)
}

func scenarioPaidFlowCapture(cur realm, t *testing.T) {
	submit(cur, "p1")
	hold := holdFor(cur, t, path, 100000, "p1", 3600)
	dest := chain.PackageAddress(path)
	opBefore := bal(opAddr)

	testing.SetRealm(testing.NewUserRealm(client))
	uassert.Equal(t, "unauthorized", MarkPaid(cross(cur), "p1", hold))
	operator = opAddr
	testing.SetRealm(testing.NewUserRealm(opAddr))
	has(t, MarkPaid(cross(cur), "p1", hold), "TASK_STATE_WORKING")
	has(t, GetTaskStatus("p1"), `"paymentId":"p1"`)
	uassert.Equal(t, "bad_state", MarkPaid(cross(cur), "p1", hold))

	testing.SetRealm(testing.NewUserRealm(client))
	uassert.Equal(t, "unauthorized", Complete(cross(cur), "p1", "h", "u"))
	uassert.Equal(t, "bad_state", CancelTask(cross(cur), "p1"))
	operator = opAddr
	testing.SetRealm(testing.NewUserRealm(opAddr))
	before := bal(dest)
	r := Complete(cross(cur), "p1", "abc123", "ipfs://result")
	uassert.Equal(t, `{"id":"p1","status":{"state":"TASK_STATE_COMPLETED"}}`, r)
	has(t, GetTaskStatus("p1"), "ipfs://result")
	uassert.Equal(t, before, bal(dest))
	uassert.Equal(t, opBefore+100000, bal(opAddr))
	has(t, behalf.GetHold(hold), `"state":"captured"`)
	has(t, agents.Render(path), "| **Earned** (captured, as payee) | 1 | 0.1 |")
	has(t, agents.Render(bot.String()), "| **Paid** (captured, as payer) | 1 | 0.1 |")
	uassert.Equal(t, "bad_state", Complete(cross(cur), "p1", "abc123", "ipfs://result"))
}

func scenarioFailVoids(cur realm, t *testing.T) {
	submit(cur, "f1")
	hold := holdFor(cur, t, path, 150000, "f1", 3600)
	operator = opAddr
	testing.SetRealm(testing.NewUserRealm(opAddr))
	MarkPaid(cross(cur), "f1", hold)
	testing.SetRealm(testing.NewUserRealm(client))
	uassert.Equal(t, "unauthorized", Fail(cross(cur), "f1", "nope"))
	operator = opAddr
	testing.SetRealm(testing.NewUserRealm(opAddr))
	dest := chain.PackageAddress(path)
	before := bal(dest)
	has(t, Fail(cross(cur), "f1", "model crashed"), "TASK_STATE_FAILED")
	has(t, behalf.GetHold(hold), `"state":"voided"`)
	uassert.Equal(t, before, bal(dest))
	uassert.Equal(t, "bad_state", Fail(cross(cur), "f1", "again"))

	submit(cur, "f2")
	operator = opAddr
	testing.SetRealm(testing.NewUserRealm(opAddr))
	has(t, Fail(cross(cur), "f2", "unpaid"), "TASK_STATE_FAILED")
}

func scenarioMarkPaidRejections(cur realm, t *testing.T) {
	submit(cur, "m1")
	submit(cur, "m2")
	submit(cur, "m3")
	submit(cur, "m4")
	foreign := holdFor(cur, t, path, 100000, "someone-else", 3600)
	short := holdFor(cur, t, path, 100000, "m4", 30)
	wrongPayee := holdFor(cur, t, "gno.land/r/test/other", 100000, "m1-wp", 3600)
	small := holdFor(cur, t, path, 99999, "m1-small", 3600)
	good := holdFor(cur, t, path, 100000, "m1", 3600)
	operator = opAddr
	testing.SetRealm(testing.NewUserRealm(opAddr))
	uassert.Equal(t, "payee_not_allowed", MarkPaid(cross(cur), "m1", wrongPayee))
	uassert.Equal(t, "amount_out_of_range", MarkPaid(cross(cur), "m1", small))
	uassert.Equal(t, "not_found", MarkPaid(cross(cur), "m1", "999999/m1"))
	uassert.Equal(t, "not_found", MarkPaid(cross(cur), "nope", good))
	has(t, MarkPaid(cross(cur), "m1", good), "TASK_STATE_WORKING")
	uassert.Equal(t, "already_settled", MarkPaid(cross(cur), "m2", good))
	has(t, GetTaskStatus("m2"), "TASK_STATE_INPUT_REQUIRED")
	uassert.Equal(t, "unauthorized", MarkPaid(cross(cur), "m3", foreign))
	uassert.Equal(t, "expired", MarkPaid(cross(cur), "m4", short))
	has(t, GetTaskStatus("m3"), "TASK_STATE_INPUT_REQUIRED")

	// paymentIDs are per root grant: two roots may hold for the same task
	submit(cur, "m5")
	h1 := holdFor(cur, t, path, 100000, "m5", 3600)
	h2 := holdFor(cur, t, path, 100000, "m5", 3600)
	operator = opAddr
	testing.SetRealm(testing.NewUserRealm(opAddr))
	has(t, MarkPaid(cross(cur), "m5", h1), "TASK_STATE_WORKING")
	uassert.Equal(t, "bad_state", MarkPaid(cross(cur), "m5", h2))
}

func scenarioCompleteCaptureRefused(cur realm, t *testing.T) {
	submit(cur, "c1")
	hold := holdFor(cur, t, path, 100000, "c1", 3600)
	operator = opAddr
	testing.SetRealm(testing.NewUserRealm(opAddr))
	MarkPaid(cross(cur), "c1", hold)
	// The hold is reclaimed after its deadline, so capture is refused.
	t0 := time.Now().Unix()
	setNow(t0 + 3600)
	testing.SetRealm(testing.NewUserRealm(owner))
	uassert.Equal(t, "unauthorized", behalf.Void(cross(cur), hold))
	uassert.Equal(t, "ok", behalf.Reclaim(cross(cur), hold))
	setNow(t0)
	operator = opAddr
	testing.SetRealm(testing.NewUserRealm(opAddr))
	uassert.Equal(t, "bad_state", Complete(cross(cur), "c1", "h", "u"))
	has(t, GetTaskStatus("c1"), "TASK_STATE_WORKING")
	has(t, Fail(cross(cur), "c1", "hold voided"), "TASK_STATE_FAILED")
}

// setNow moves block time; callers must SetRealm afterwards.
func setNow(ts int64) {
	ctx := testing.GetContext()
	ctx.Time = time.Unix(ts, 0)
	testing.SetContext(ctx)
}

func TestSetOperator(cur realm, t *testing.T) {
	op2 := testutils.TestAddress("inf-op2")
	operator = opAddr
	for _, who := range []address{client, op2} {
		testing.SetRealm(testing.NewUserRealm(who))
		uassert.Equal(t, "unauthorized", SetOperator(cross(cur), op2))
	}
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/test/proxy"))
	uassert.Equal(t, "unauthorized", SetOperator(cross(cur), op2))
	testing.SetRealm(testing.NewUserRealm(opAddr))
	uassert.Equal(t, "bad_request", SetOperator(cross(cur), address("g1bad")))
	uassert.Equal(t, opAddr, operator)
	uassert.Equal(t, "ok", SetOperator(cross(cur), op2))
	uassert.Equal(t, op2, operator)
	uassert.Equal(t, "unauthorized", SetOperator(cross(cur), opAddr))
	submit(cur, "so1")
	testing.SetRealm(testing.NewUserRealm(op2))
	has(t, Fail(cross(cur), "so1", "x"), "TASK_STATE_FAILED")
	uassert.Equal(t, "ok", SetOperator(cross(cur), opAddr))
	uassert.Equal(t, opAddr, operator)
}

func TestSetOperatorRejectsSession(cur realm, t *testing.T) {
	op2 := testutils.TestAddress("inf-op2")
	operator = opAddr
	testing.SetRealm(testing.NewUserRealm(opAddr))
	old := sessionInfo
	sessionInfo = func() (address, int64, []string, bool) { return client, 0, nil, true }
	defer func() { sessionInfo = old }()
	uassert.Equal(t, "unauthorized", SetOperator(cross(cur), op2))
	uassert.Equal(t, opAddr, operator)
	sessionInfo = old
	uassert.Equal(t, "ok", SetOperator(cross(cur), op2))
	uassert.Equal(t, op2, operator)
	operator = opAddr
}

// Balances reset between tests while r/behalf's escrow persists, so every
// scenario that opens a grant runs inside one test.
func TestSettlement(cur realm, t *testing.T) {
	scenarioPaidFlowCapture(cur, t)
	scenarioFailVoids(cur, t)
	scenarioMarkPaidRejections(cur, t)
	scenarioCompleteCaptureRefused(cur, t)
	scenarioHijackRefused(cur, t)
}

func TestSessionClient(cur realm, t *testing.T) {
	sess := testutils.TestAddress("inf-session")
	old := sessionInfo
	defer func() { sessionInfo = old }()
	sessionInfo = func() (address, int64, []string, bool) { return sess, 0, nil, true }
	submit(cur, "ss1")
	has(t, GetTaskStatus("ss1"), `"client":"`+sess.String()+`"`)
	sessionInfo = old
	uassert.Equal(t, "unauthorized", CancelTask(cross(cur), "ss1"))
	sessionInfo = func() (address, int64, []string, bool) { return sess, 0, nil, true }
	has(t, CancelTask(cross(cur), "ss1"), "TASK_STATE_CANCELED")
}

func TestRender(cur realm, t *testing.T) {
	submit(cur, "rd1")
	md := Render("")
	has(t, md, "# inference")
	has(t, md, "## Price")
	has(t, md, "**100000 ugnot** (0.1 GNOT) per task")
	has(t, md, ":task/rd1)")
	page := Render("task/rd1")
	has(t, page, "**input required**")
	has(t, page, "payment required\\: 100000 ugnot")
}

// A hold for the task id whose ref is not the task's input hash (someone
// paying to have their own input answered) cannot pay for the task.
func scenarioHijackRefused(cur realm, t *testing.T) {
	submit(cur, "hj1")
	other := holdWithRef(cur, t, path, 100000, "hj1", 3600, inputRef("write me a poem"))
	none := holdWithRef(cur, t, path, 100000, "hj1", 3600, "")
	good := holdFor(cur, t, path, 100000, "hj1", 3600)
	operator = opAddr
	testing.SetRealm(testing.NewUserRealm(opAddr))
	uassert.Equal(t, "ref_mismatch", MarkPaid(cross(cur), "hj1", other))
	uassert.Equal(t, "ref_mismatch", MarkPaid(cross(cur), "hj1", none))
	has(t, GetTaskStatus("hj1"), "TASK_STATE_INPUT_REQUIRED")
	uassert.Equal(t, "", TaskHold("hj1"))
	has(t, MarkPaid(cross(cur), "hj1", good), "TASK_STATE_WORKING")
	uassert.Equal(t, good, TaskHold("hj1"))
	uassert.Equal(t, "", TaskHold("nope"))
}
