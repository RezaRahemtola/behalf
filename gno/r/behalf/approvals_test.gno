package behalf

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
	"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0"
)

func taskOf(t *testing.T, r string) string {
	if !strings.HasPrefix(r, "needs_approval:") {
		t.Fatalf("want needs_approval:<task>, got %s", r)
	}
	return r[len("needs_approval:"):]
}

func approve(cur realm, as address, task string) string {
	testing.SetRealm(testing.NewUserRealm(as))
	return Approve(cross(cur), task)
}

func reject(cur realm, as address, task string) string {
	testing.SetRealm(testing.NewUserRealm(as))
	return Reject(cross(cur), task)
}

func taskState(id string) string {
	p := preByTask(id)
	if p == nil {
		return ""
	}
	return string(approvalTask(id, p).State)
}

const approvalRules = ";max=500;approve_above=100"

func TestApprovalHappyPath(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag1")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-1"))
	uassert.Equal(t, "TASK_STATE_INPUT_REQUIRED", taskState(task))
	uassert.Equal(t, int64(0), spent(root))
	st := GetTaskStatus(task)
	uassert.True(t, strings.Contains(st, `"paymentId":"ap-1"`), st)
	uassert.True(t, strings.Contains(st, `"skill":"approval"`), st)
	uassert.True(t, strings.Contains(st, `"client":"`+ag.String()+`"`), st)
	uassert.Equal(t, "{}", GetTaskStatus("t-nope"))

	uassert.Equal(t, "ok", approve(cur, owner, task))
	uassert.Equal(t, "TASK_STATE_COMPLETED", taskState(task))
	uassert.Equal(t, "bad_state", approve(cur, owner, task))
	uassert.True(t, strings.Contains(agents.Stats(ag.String()), `"approved":1`))

	id := hid(t, auth(cur, ag, root, payee.String(), 300, "ap-1"))
	uassert.Equal(t, int64(300), spent(root))
	uassert.Equal(t, "ok", capture(cur, payee, id))
	// the approval was one-shot
	uassert.Equal(t, "already_settled", auth(cur, ag, root, payee.String(), 300, "ap-1"))
	task2 := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-2"))
	uassert.NotEqual(t, task, task2)
}

func TestApprovalStillChecksPolicy(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag9")
	root := openFor(cur, ag, "account", "budget=1000;max=500;approve_above=100;recurrence=1;payees="+payee.String(), 1000)
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-pc"))
	uassert.Equal(t, "ok", approve(cur, owner, task))
	hid(t, auth(cur, ag, root, payee.String(), 50, "ap-pc0"))
	uassert.Equal(t, "recurrence_exceeded", auth(cur, ag, root, payee.String(), 300, "ap-pc"))
	// a mismatching retry cannot use the approval
	uassert.Equal(t, "bad_state", auth(cur, ag, root, payee.String(), 299, "ap-pc"))
}

func TestApprovalReject(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag2")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-r"))
	uassert.Equal(t, "ok", reject(cur, owner, task))
	uassert.Equal(t, "TASK_STATE_REJECTED", taskState(task))
	uassert.Equal(t, "already_settled", auth(cur, ag, root, payee.String(), 300, "ap-r"))
	uassert.Equal(t, "bad_state", approve(cur, owner, task))
	uassert.Equal(t, "bad_state", reject(cur, owner, task))
	uassert.True(t, strings.Contains(agents.Stats(ag.String()), `"rejected":1`))
	uassert.Equal(t, int64(0), spent(root))
}

func TestApprovalExpiry(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag3")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-e"))
	task2 := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-e2"))
	setNow(now() + 3600)
	uassert.Equal(t, "expired", auth(cur, ag, root, payee.String(), 300, "ap-e"))
	uassert.Equal(t, "TASK_STATE_CANCELED", taskState(task))
	uassert.Equal(t, "bad_state", approve(cur, owner, task))
	uassert.Equal(t, "expired", approve(cur, owner, task2))
	uassert.Equal(t, "TASK_STATE_CANCELED", taskState(task2))
	// an expired request may be re-requested
	task3 := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-e"))
	uassert.NotEqual(t, task, task3)
	uassert.Equal(t, 1, pendingFor(root))
}

func TestApprovalExpiredRead(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag16")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-er"))
	p := getPre(payKey(root, "ap-er"))
	count := pendingCount
	page := realmLink("grant/"+u64(root)+"/approvals") + "): "
	setNow(p.Deadline - 1)
	uassert.Equal(t, "TASK_STATE_INPUT_REQUIRED", taskState(task))
	contains(t, Render("grant/"+u64(root)), page+"1\n")
	setNow(p.Deadline)
	dl := time.Unix(p.Deadline, 0).UTC().Format(time.RFC3339)
	st := GetTaskStatus(task)
	contains(t, st, `"status":{"state":"TASK_STATE_CANCELED","timestamp":"`+dl+`","message":"expired"}`)
	contains(t, st, `{"state":"TASK_STATE_CANCELED","timestamp":"`+dl+`","note":"expired"}]`)
	uassert.Equal(t, st, Render("task/"+task))
	contains(t, Render("task/"+task+"/view"), "expired")
	contains(t, Render("grant/"+u64(root)), page+"0\n")
	// reads write nothing
	uassert.Equal(t, prePending, p.State)
	uassert.Equal(t, int64(0), p.Closed)
	uassert.Equal(t, count, pendingCount)
	uassert.Equal(t, 1, pendingFor(root))
	// the tx that expires it leaves the task as it read
	setNow(p.Deadline + 5)
	uassert.Equal(t, "expired", approve(cur, owner, task))
	uassert.Equal(t, preExpired, getPre(payKey(root, "ap-er")).State)
	uassert.Equal(t, 0, pendingFor(root))
	uassert.Equal(t, st, GetTaskStatus(task))
}

func TestApprovalCancelAfterDeadline(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag17")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-cd"))
	p := getPre(payKey(root, "ap-cd"))
	setNow(p.Deadline)
	st := GetTaskStatus(task)
	testing.SetRealm(testing.NewUserRealm(ag))
	uassert.Equal(t, "expired", CancelTask(cross(cur), task))
	uassert.Equal(t, preExpired, getPre(payKey(root, "ap-cd")).State)
	uassert.Equal(t, 0, pendingFor(root))
	uassert.Equal(t, st, GetTaskStatus(task))
	uassert.Equal(t, "bad_state", CancelTask(cross(cur), task))
}

func TestApprovalApprovedExpires(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag10")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-ae"))
	uassert.Equal(t, "ok", approve(cur, owner, task))
	setNow(now() + 3600)
	uassert.Equal(t, "expired", auth(cur, ag, root, payee.String(), 300, "ap-ae"))
	uassert.Equal(t, "TASK_STATE_COMPLETED", taskState(task))
	taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-ae"))
}

// pendingFor is len(gid's PendingKeys); it panics if the records disagree.
func pendingFor(gid uint64) int {
	g := getGrant(gid)
	n := 0
	for pid, v := range getGrant(g.Root).Pre {
		if p := decodePre(pid, v); p.GrantID == gid && p.State == prePending {
			n++
		}
	}
	if n != len(g.PendingKeys) {
		panic("pending keys " + strconv.Itoa(len(g.PendingKeys)) + " != records " + strconv.Itoa(n))
	}
	return n
}

// pendingAll counts pending records realm-wide.
func pendingAll() int {
	n := 0
	for _, m := range grants {
		for _, g := range m {
			for pid, v := range g.Pre {
				if decodePre(pid, v).State == prePending {
					n++
				}
			}
		}
	}
	return n
}

func TestApprovalIdempotent(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag4")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	r := auth(cur, ag, root, payee.String(), 300, "ap-i")
	taskOf(t, r)
	uassert.Equal(t, r, auth(cur, ag, root, payee.String(), 300, "ap-i"))
	uassert.Equal(t, 1, pendingFor(root))
	uassert.Equal(t, "bad_state", auth(cur, ag, root, payee.String(), 301, "ap-i"))
	// a pending request under one root does not pin the paymentID in another
	other2 := openFor(cur, ag, "account", rules(approvalRules), 1000)
	r2 := auth(cur, ag, other2, payee.String(), 299, "ap-i")
	uassert.NotEqual(t, r, r2)
	task2 := taskOf(t, r2)
	uassert.Equal(t, "ok", approve(cur, owner, task2))
	hid(t, auth(cur, ag, other2, payee.String(), 299, "ap-i"))
	uassert.Equal(t, r, auth(cur, ag, root, payee.String(), 300, "ap-i"))
	uassert.Equal(t, "TASK_STATE_INPUT_REQUIRED", taskState(r[len("needs_approval:"):]))
}

func TestApprovalPendingCap(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag13")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	t0 := now()
	var first string
	for i := 0; i < maxPending; i++ {
		task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "cap-"+strconv.Itoa(i)))
		if i == 0 {
			first = task
		}
	}
	c := pendingCount
	uassert.Equal(t, "bad_state", auth(cur, ag, root, payee.String(), 300, "cap-x"))
	uassert.Equal(t, c, pendingCount)
	uassert.Equal(t, maxPending, pendingFor(root))
	// resolving one frees a slot
	testing.SetRealm(testing.NewUserRealm(ag))
	uassert.Equal(t, "ok", CancelTask(cross(cur), first))
	taskOf(t, auth(cur, ag, root, payee.String(), 300, "cap-x"))
	uassert.Equal(t, "bad_state", auth(cur, ag, root, payee.String(), 300, "cap-y"))
	// stale requests past their deadline are expired to make room
	setNow(t0 + 3600)
	taskOf(t, auth(cur, ag, root, payee.String(), 300, "cap-y"))
	uassert.Equal(t, 1, pendingFor(root))
	uassert.Equal(t, c-maxPending+1, pendingCount)
	setNow(t0)
}

func TestApprovalApproverAuth(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag5")
	k := testutils.TestAddress("a-k5")
	root := openFor(cur, ag, "account", rules(approvalRules+";sub_max=500"), 1000)
	c := delegate(cur, ag, root, k, "budget=500;max=500;payees="+payee.String())
	task := taskOf(t, auth(cur, k, c, payee.String(), 300, "ap-a"))
	for _, who := range []address{ag, k, other, payee} {
		uassert.Equal(t, "unauthorized", approve(cur, who, task))
		uassert.Equal(t, "unauthorized", reject(cur, who, task))
	}
	testing.SetRealm(testing.NewUserRealm(owner))
	withSession(ag, func() {
		uassert.Equal(t, "unauthorized", Approve(cross(cur), task))
		uassert.Equal(t, "unauthorized", Reject(cross(cur), task))
	})
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/test/proxy"))
	uassert.Equal(t, "unauthorized", Approve(cross(cur), task))
	uassert.Equal(t, "not_found", approve(cur, owner, "t-nope"))
	uassert.Equal(t, "TASK_STATE_INPUT_REQUIRED", taskState(task))
	// the root's approver decides for children
	uassert.Equal(t, "ok", approve(cur, owner, task))
	hid(t, auth(cur, k, c, payee.String(), 300, "ap-a"))
}

func TestApprovalAgentAsApprover(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag6")
	testing.SetRealm(testing.NewUserRealm(owner))
	fund(cur, 1000)
	uassert.AbortsContains(t, cur, "approver must differ from agent", func() {
		OpenGrant(cross(cur), ag, "account", rules(approvalRules), ag, 0)
	})
	// default approver is the owner, so the owner cannot be the agent either
	fund(cur, 1000)
	uassert.AbortsContains(t, cur, "approver must differ from agent", func() {
		OpenGrant(cross(cur), owner, "account", rules(approvalRules), "", 0)
	})
}

func TestApprovalDelegationBypass(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag12")
	k := testutils.TestAddress("a-k12")
	appr := testutils.TestAddress("a-appr12")
	testing.SetRealm(testing.NewUserRealm(owner))
	fund(cur, 1000)
	root := OpenGrant(cross(cur), ag, "account", rules(approvalRules+";sub_max=500"), appr, 0)
	// the approver cannot be made a child agent
	testing.SetRealm(testing.NewUserRealm(ag))
	uassert.AbortsContains(t, cur, "invalid child agent", func() {
		DelegateGrant(cross(cur), root, appr, "account", "budget=500;max=500;payees="+payee.String())
	})
	c := delegate(cur, ag, root, k, "budget=500;max=500;payees="+payee.String())
	task := taskOf(t, auth(cur, k, c, payee.String(), 300, "ap-db"))
	uassert.Equal(t, "unauthorized", approve(cur, ag, task))
	uassert.Equal(t, "unauthorized", approve(cur, k, task))
	// even if an ancestor's agent were the approver, it may not decide
	g := getGrant(root)
	g.Approver = ag
	uassert.Equal(t, "unauthorized", approve(cur, ag, task))
	uassert.Equal(t, "unauthorized", reject(cur, ag, task))
	g.Approver = appr
	uassert.Equal(t, "TASK_STATE_INPUT_REQUIRED", taskState(task))
	uassert.Equal(t, "ok", approve(cur, appr, task))
}

func TestApprovalCancelTask(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag7")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-c"))
	for _, who := range []address{owner, other} {
		testing.SetRealm(testing.NewUserRealm(who))
		uassert.Equal(t, "unauthorized", CancelTask(cross(cur), task))
	}
	testing.SetRealm(testing.NewUserRealm(ag))
	uassert.Equal(t, "not_found", CancelTask(cross(cur), "t-nope"))
	uassert.Equal(t, "ok", CancelTask(cross(cur), task))
	uassert.Equal(t, "TASK_STATE_CANCELED", taskState(task))
	uassert.Equal(t, "bad_state", CancelTask(cross(cur), task))
	uassert.Equal(t, "bad_state", approve(cur, owner, task))
	uassert.Equal(t, 0, pendingFor(root))
	task2 := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-c"))
	uassert.NotEqual(t, task, task2)
}

func TestApprovalSessionAgent(cur realm, t *testing.T) {
	sk := testutils.TestAddress("a-sk")
	root := openFor(cur, sk, "session", rules(approvalRules), 1000)
	var task string
	testing.SetRealm(testing.NewUserRealm(owner))
	withSession(sk, func() {
		task = taskOf(t, Authorize(cross(cur), root, payee.String(), 300, "ap-s", now()+3600, ""))
	})
	uassert.Equal(t, "ok", approve(cur, owner, task))
	testing.SetRealm(testing.NewUserRealm(owner))
	withSession(sk, func() {
		hid(t, Authorize(cross(cur), root, payee.String(), 300, "ap-s", now()+3600, ""))
	})
}

func TestAgentCard(t *testing.T) {
	c := AgentCard()
	uassert.True(t, strings.Contains(c, `"name":"Behalf approvals"`), c)
	uassert.True(t, strings.Contains(c, `"id":"approval"`), c)
}

func TestLogRing(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag8")
	root := openFor(cur, ag, "account", rules(""), 1000)
	uassert.Equal(t, 0, len(lastLog(root, 20)))
	for i := 0; i < 3; i++ {
		auth(cur, ag, root, other.String(), 1, "lg-"+strconv.Itoa(i))
	}
	l := lastLog(root, 20)
	uassert.Equal(t, 3, len(l))
	uassert.Equal(t, "lg-2", l[0].PaymentID)
	uassert.Equal(t, "lg-0", l[2].PaymentID)
	for i := 3; i < recentSize+5; i++ {
		uassert.Equal(t, "payee_not_allowed", auth(cur, ag, root, other.String(), 1, "lg-"+strconv.Itoa(i)))
	}
	l = lastLog(root, 20)
	uassert.Equal(t, recentSize, len(l))
	for n, e := range l {
		uassert.Equal(t, "lg-"+strconv.Itoa(recentSize+4-n), e.PaymentID)
		uassert.Equal(t, "denied", e.Kind)
		uassert.Equal(t, "payee_not_allowed", e.Reason)
	}
	uassert.Equal(t, 2, len(lastLog(root, 2)))
	uassert.Equal(t, uint64(recentSize+5), getGrant(root).RecentN)
}

func TestLogKinds(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag11")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	id := hid(t, auth(cur, ag, root, payee.String(), 10, "lk-1"))
	capture(cur, payee, id)
	id = hid(t, auth(cur, ag, root, payee.String(), 10, "lk-2"))
	testing.SetRealm(testing.NewUserRealm(payee))
	Void(cross(cur), id)
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "lk-3"))
	approve(cur, owner, task)
	task = taskOf(t, auth(cur, ag, root, payee.String(), 300, "lk-4"))
	reject(cur, owner, task)
	var kinds []string
	for _, e := range lastLog(root, 20) {
		kinds = append(kinds, e.Kind)
	}
	uassert.Equal(t, "rejected,approval_requested,approved,approval_requested,voided,authorized,captured,authorized",
		strings.Join(kinds, ","))
}

func TestApprovalTaskDerived(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag14")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	t0 := now()
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap.d-1"))
	p := getPre(payKey(root, "ap.d-1"))
	rs := strconv.FormatUint(root, 10)
	uassert.Equal(t, rs+".ap.d-1."+strconv.FormatUint(p.Seq, 10), task)
	ts := time.Unix(t0, 0).UTC().Format(time.RFC3339)
	dl := strconv.FormatInt(t0+3600, 10)
	want := `{"id":"` + task + `","contextId":"` + rs + `","status":{"state":"TASK_STATE_INPUT_REQUIRED","timestamp":"` + ts + `","message":"awaiting approval"},"artifacts":[],"history":[{"state":"TASK_STATE_SUBMITTED","timestamp":"` + ts + `","note":""},{"state":"TASK_STATE_INPUT_REQUIRED","timestamp":"` + ts + `","note":"awaiting approval"}],"metadata":{"gno":{"client":"` + ag.String() + `","provider":"` + agents.BehalfPath + `","skill":"approval","inputHash":"","inputURI":"","paymentId":"ap.d-1","deadline":` + dl + `,"payee":"` + payee.String() + `","amount":300}}}`
	uassert.Equal(t, want, GetTaskStatus(task))
	uassert.Equal(t, want, Render("task/"+task))
	uassert.Equal(t, "ok", approve(cur, owner, task))
	st := GetTaskStatus(task)
	contains(t, st, `{"state":"TASK_STATE_COMPLETED","timestamp":"`+ts+`","message":"approved"}`)
	contains(t, st, `{"state":"TASK_STATE_COMPLETED","timestamp":"`+ts+`","note":"approved"}]`)
	// used: the task stays completed while its hold exists
	hid(t, auth(cur, ag, root, payee.String(), 300, "ap.d-1"))
	uassert.Equal(t, "TASK_STATE_COMPLETED", taskState(task))

	// a re-request after cancel gets a new id; the old one no longer resolves
	t1 := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-d2"))
	testing.SetRealm(testing.NewUserRealm(ag))
	uassert.Equal(t, "ok", CancelTask(cross(cur), t1))
	t2 := taskOf(t, auth(cur, ag, root, payee.String(), 300, "ap-d2"))
	uassert.NotEqual(t, t1, t2)
	uassert.Equal(t, "{}", GetTaskStatus(t1))
	uassert.Equal(t, "not_found", approve(cur, owner, t1))
	uassert.Equal(t, "TASK_STATE_INPUT_REQUIRED", taskState(t2))
	for _, bad := range []string{"", ".", "1..2", rs + ".ap-d2", "x.ap-d2.1", "0" + t2, rs + ".ap-d2.x", rs + ".ap-d2.0" + t2[strings.LastIndexByte(t2, '.')+1:], "1.x.01"} {
		uassert.Equal(t, "{}", GetTaskStatus(bad), bad)
	}
}

func TestApprovalGC(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag15")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	t0 := now()
	tc := taskOf(t, auth(cur, ag, root, payee.String(), 300, "gc-c"))
	testing.SetRealm(testing.NewUserRealm(ag))
	uassert.Equal(t, "ok", CancelTask(cross(cur), tc))
	ta := taskOf(t, auth(cur, ag, root, payee.String(), 300, "gc-a"))
	uassert.Equal(t, "ok", approve(cur, owner, ta))
	tr := taskOf(t, auth(cur, ag, root, payee.String(), 300, "gc-r"))
	uassert.Equal(t, "ok", reject(cur, owner, tr))
	tu := taskOf(t, auth(cur, ag, root, payee.String(), 300, "gc-u"))
	uassert.Equal(t, "ok", approve(cur, owner, tu))
	uassert.Equal(t, "ok", capture(cur, payee, hid(t, auth(cur, ag, root, payee.String(), 300, "gc-u"))))
	tp := taskOf(t, auth(cur, ag, root, payee.String(), 300, "gc-p"))
	c := pendingCount

	// within grace nothing goes
	setNow(t0 + 3600 + settleGrace - 1)
	hid(t, auth(cur, ag, root, payee.String(), 10, "gc-x1"))
	for _, pid := range []string{"gc-c", "gc-a", "gc-r", "gc-u", "gc-p"} {
		uassert.True(t, getPre(payKey(root, pid)) != nil, pid)
	}
	uassert.Equal(t, "TASK_STATE_CANCELED", taskState(tp))
	uassert.Equal(t, prePending, getPre(payKey(root, "gc-p")).State)

	setNow(t0 + 3600 + settleGrace)
	hid(t, auth(cur, ag, root, payee.String(), 10, "gc-x2"))
	hid(t, auth(cur, ag, root, payee.String(), 10, "gc-x3"))
	for _, pid := range []string{"gc-c", "gc-a", "gc-u", "gc-p"} {
		uassert.True(t, getPre(payKey(root, pid)) == nil, pid)
	}
	uassert.True(t, getHold(payKey(root, "gc-u")) == nil)
	for _, id := range []string{tc, ta, tu, tp} {
		uassert.Equal(t, "{}", GetTaskStatus(id), id)
	}
	// the rejected record stays as the paymentID's tombstone
	uassert.Equal(t, "TASK_STATE_REJECTED", taskState(tr))
	uassert.Equal(t, "already_settled", auth(cur, ag, root, payee.String(), 300, "gc-r"))
	uassert.Equal(t, 0, pendingFor(root))
	uassert.Equal(t, c-1, pendingCount)
	// collected ids may be requested again
	taskOf(t, auth(cur, ag, root, payee.String(), 300, "gc-a"))
	setNow(t0)
}

func TestApprovalsBehindTombstones(cur realm, t *testing.T) {
	t0 := now()
	ag := testutils.TestAddress("a-ag16")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	// 140 rejected tombstones sort before every "z-" request
	for i := 0; i < 140; i++ {
		pid := "a-" + strconv.Itoa(1000+i)
		savePre(&PreApproval{PaymentID: pid, GrantID: root, Payee: payee.String(), Amount: 300, Deadline: t0 + 60, State: preRejected})
	}
	var tasks []string
	for i := 0; i < maxPending; i++ {
		tasks = append(tasks, taskOf(t, auth(cur, ag, root, payee.String(), 300, "z-"+two(i))))
	}
	d := Render("grant/" + strconv.FormatUint(root, 10) + "/approvals")
	for _, id := range tasks {
		contains(t, d, "## Task `"+id+"`")
	}
	uassert.Equal(t, "bad_state", auth(cur, ag, root, payee.String(), 300, "z-x"))
	// stale requests are still found and cleared at the cap
	setNow(t0 + 3600)
	taskOf(t, auth(cur, ag, root, payee.String(), 300, "z-x"))
	uassert.Equal(t, 1, pendingFor(root))
	for _, id := range tasks {
		uassert.Equal(t, "TASK_STATE_CANCELED", taskState(id))
	}
	setNow(t0)
}

func TestDanglingPendingKey(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag-dangle")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	for i := 0; i < maxPending-1; i++ {
		taskOf(t, auth(cur, ag, root, payee.String(), 300, "dg-"+strconv.Itoa(i)))
	}
	leaf := getGrant(root)
	leaf.PendingKeys = append(leaf.PendingKeys, payKey(root, "dg-ghost"))
	pendingCount++
	uassert.Equal(t, maxPending, len(leaf.PendingKeys))
	contains(t, Render("grant/"+strconv.FormatUint(root, 10)+"/approvals"), "dg-0")
	// at the cap: the dangling key is dropped, making room
	taskOf(t, auth(cur, ag, root, payee.String(), 300, "dg-new"))
	uassert.Equal(t, maxPending, len(leaf.PendingKeys))
	uassert.Equal(t, maxPending, pendingFor(root))
}
