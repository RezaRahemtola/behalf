package behalf

import (
	"chain"
	"strconv"
	"strings"
	"time"

	"gno.land/p/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/a2a/v0"
	"gno.land/p/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/policy/v0"
	"gno.land/p/nt/avl/v0"
	"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0"
)

// PreApproval is a human decision on one payment that exceeded approve_above.
// Approved, it lets exactly one Authorize with the same paymentID, grant, payee
// and amount skip approve_above before Deadline.
type PreApproval struct {
	PaymentID string
	GrantID   uint64 // leaf grant
	Payee     string
	Amount    int64
	Deadline  int64
	TaskID    string
	State     string // pending | approved | used | rejected | expired | cancelled
}

const (
	prePending    = "pending"
	preApproved   = "approved"
	preUsed       = "used"
	preRejected   = "rejected"
	preExpired    = "expired"
	preCancelled  = "cancelled"
	skillApproval = "approval"
	// maxPending caps pending approvals per leaf grant.
	maxPending = 16
)

var (
	tasks = a2a.NewStore()
	pre   avl.Tree // payKey -> *PreApproval
	// preTasks finds a pre-approval by its task.
	preTasks avl.Tree // taskID -> *PreApproval
	// pending indexes pending pre-approvals; entries leave on any resolution.
	pending avl.Tree // idKey(grant)+"/"+taskID -> payKey
	// pendingCount is pending.Size(); it includes requests past their deadline
	// until something expires them.
	pendingCount int
)

// live reports a pre-approval that still governs its paymentID.
func (p *PreApproval) live() bool { return p.State == prePending || p.State == preApproved }

func pendingKey(p *PreApproval) string { return idKey(p.GrantID) + "/" + p.TaskID }

func getPre(pk string) *PreApproval {
	v := pre.Get(pk)
	if v == nil {
		return nil
	}
	return v.(*PreApproval)
}

func preByTask(taskID string) *PreApproval {
	v := preTasks.Get(taskID)
	if v == nil {
		return nil
	}
	return v.(*PreApproval)
}

// pendingOf counts leaf's pending pre-approvals, expiring those past their
// deadline. Stops counting at maxPending live entries.
func pendingOf(gid uint64, now int64) int {
	var stale []*PreApproval
	n := 0
	pending.Iterate(idKey(gid)+"/", idKey(gid)+"0", func(_ string, v any) bool {
		p := getPre(v.(string))
		if now >= p.Deadline {
			stale = append(stale, p)
			return false
		}
		n++
		return n >= maxPending
	})
	for _, p := range stale {
		expirePre(p, now)
	}
	return n
}

func approvalsURL(gid uint64) string {
	return "/r/" + strings.TrimPrefix(agents.BehalfPath, "gno.land/r/") + ":grant/" + strconv.FormatUint(gid, 10) + "/approvals"
}

func requestApproval(leaf, root *Grant, payee string, amount int64, paymentID string, deadline, now int64) string {
	if pendingOf(leaf.ID, now) >= maxPending {
		appendLog(leaf.ID, "denied", reasonBadState, payee, amount, paymentID)
		return reasonBadState
	}
	t, err := tasks.Submit("", leaf.Agent.String(), agents.BehalfPath, skillApproval, "", "", "", deadline, now)
	if err != nil {
		panic("behalf: " + err.Error())
	}
	if err := tasks.Move(t.ID, a2a.StateInputRequired, "awaiting approval", now); err != nil {
		panic("behalf: " + err.Error())
	}
	if err := tasks.SetPayment(t.ID, paymentID); err != nil {
		panic("behalf: " + err.Error())
	}
	p := &PreApproval{
		PaymentID: paymentID, GrantID: leaf.ID, Payee: payee, Amount: amount,
		Deadline: deadline, TaskID: t.ID, State: prePending,
	}
	pk := payKey(root.ID, paymentID)
	pre.Set(pk, p)
	preTasks.Set(t.ID, p)
	pending.Set(pendingKey(p), pk)
	pendingCount++
	chain.Emit("ApprovalRequested",
		"task", t.ID,
		"grant", strconv.FormatUint(leaf.ID, 10),
		"amount", strconv.FormatInt(amount, 10),
		"payee", payee,
		"paymentId", paymentID,
		"owner", root.Owner.String(),
		"approver", root.Approver.String(),
		"url", approvalsURL(leaf.ID),
	)
	appendLog(leaf.ID, "approval_requested", "", payee, amount, paymentID)
	return policy.ReasonNeedsApproval + ":" + t.ID
}

// closePre moves a live pre-approval to a final state; a pending one also
// closes its task with taskState.
func closePre(p *PreApproval, state string, taskState a2a.State, note string, now int64) {
	if p.State == prePending {
		if err := tasks.Move(p.TaskID, taskState, note, now); err != nil {
			panic("behalf: " + err.Error())
		}
		pending.Remove(pendingKey(p))
		pendingCount--
	}
	p.State = state
}

func expirePre(p *PreApproval, now int64) {
	closePre(p, preExpired, a2a.StateCanceled, "expired", now)
	chain.Emit("ApprovalExpired", "task", p.TaskID, "grant", strconv.FormatUint(p.GrantID, 10), "paymentId", p.PaymentID)
	appendLog(p.GrantID, "cancelled", policy.ReasonExpired, p.Payee, p.Amount, p.PaymentID)
}

// isGrantAgent reports whether addr is the agent of g or of any ancestor; no
// agent may approve spending in its own delegation chain.
func isGrantAgent(g *Grant, addr address) bool {
	if g.Agent == addr {
		return true
	}
	for _, a := range ancestors(g) {
		if a.Agent == addr {
			return true
		}
	}
	return false
}

// decide checks that the caller may approve or reject taskID now.
func decide(cur realm, taskID string) (*PreApproval, *Grant, string) {
	p := preByTask(taskID)
	if p == nil {
		return nil, nil, reasonNotFound
	}
	leaf := mustGrant(p.GrantID)
	root := mustGrant(leaf.Root)
	if !isMasterUser(cur, root.Approver) || isGrantAgent(leaf, cur.Previous().Address()) {
		return nil, nil, reasonUnauth
	}
	if p.State != prePending {
		return nil, nil, reasonBadState
	}
	now := time.Now().Unix()
	if now >= p.Deadline {
		expirePre(p, now)
		return nil, nil, policy.ReasonExpired
	}
	return p, leaf, policy.ReasonOK
}

// Approve lets the root grant's approver allow one pending payment above
// approve_above; the agent then retries Authorize with the same paymentID.
func Approve(cur realm, taskID string) string {
	p, leaf, r := decide(cur, taskID)
	if r != policy.ReasonOK {
		return r
	}
	closePre(p, preApproved, a2a.StateCompleted, "approved", time.Now().Unix())
	chain.Emit("ApprovalGranted", "task", taskID, "grant", strconv.FormatUint(p.GrantID, 10), "paymentId", p.PaymentID)
	agents.Record(cross(cur), leaf.Agent.String(), "approved", p.Payee, p.Amount)
	appendLog(p.GrantID, "approved", "", p.Payee, p.Amount, p.PaymentID)
	return policy.ReasonOK
}

// Reject refuses a pending payment; its paymentID can never be used again.
func Reject(cur realm, taskID string) string {
	p, leaf, r := decide(cur, taskID)
	if r != policy.ReasonOK {
		return r
	}
	closePre(p, preRejected, a2a.StateRejected, "rejected", time.Now().Unix())
	payments.Set(payKey(leaf.Root, p.PaymentID), "rejected")
	chain.Emit("ApprovalRejected", "task", taskID, "grant", strconv.FormatUint(p.GrantID, 10), "paymentId", p.PaymentID)
	agents.Record(cross(cur), leaf.Agent.String(), "rejected", p.Payee, p.Amount)
	appendLog(p.GrantID, "rejected", "", p.Payee, p.Amount, p.PaymentID)
	return policy.ReasonOK
}

// CancelTask lets the grant's agent withdraw its own pending approval request.
func CancelTask(cur realm, taskID string) string {
	p := preByTask(taskID)
	if p == nil {
		return reasonNotFound
	}
	if !agentMatches(cur, mustGrant(p.GrantID)) {
		return reasonUnauth
	}
	if p.State != prePending {
		return reasonBadState
	}
	closePre(p, preCancelled, a2a.StateCanceled, "cancelled by agent", time.Now().Unix())
	chain.Emit("ApprovalCancelled", "task", taskID, "grant", strconv.FormatUint(p.GrantID, 10), "paymentId", p.PaymentID)
	appendLog(p.GrantID, "cancelled", "", p.Payee, p.Amount, p.PaymentID)
	return policy.ReasonOK
}

// GetTaskStatus returns an approval task as A2A JSON, or {} if unknown.
func GetTaskStatus(taskID string) string {
	t, ok := tasks.Get(taskID)
	if !ok {
		return "{}"
	}
	return t.JSON()
}

// AgentCard describes the approvals agent as an A2A agent card.
func AgentCard() string {
	return a2a.Card{
		Name:        "Behalf approvals",
		Description: "Human approval of agent payments above a grant's approve_above threshold.",
		URL:         "https://" + agents.BehalfPath,
		Version:     "0.1.0",
		Skills: []a2a.Skill{{
			ID:          skillApproval,
			Name:        "Payment approval",
			Description: "Asks the grant's approver to approve or reject one payment.",
			Tags:        []string{"payments", "approval"},
		}},
	}.JSON()
}
