package behalf

import (
	"strconv"
	"strings"
	"testing"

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
	t, ok := tasks.Get(id)
	if !ok {
		return ""
	}
	return string(t.State)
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

func pendingFor(gid uint64) int {
	n := 0
	pending.Iterate(idKey(gid)+"/", idKey(gid)+"0", func(_ string, _ any) bool {
		n++
		return false
	})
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
		DelegateGrant(cross(cur), root, appr, "budget=500;max=500;payees="+payee.String())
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
