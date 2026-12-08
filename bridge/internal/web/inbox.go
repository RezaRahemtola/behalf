package web

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"behalf/bridge/internal/events"
)

// The approvals inbox: requests naming an approver within the lookback,
// minus those a decision event or a chain read shows settled. Only a fresh
// GetTaskStatus read lists a task as pending.

var approvalEvents = []string{"ApprovalRequested", "ApprovalGranted", "ApprovalRejected", "ApprovalExpired", "ApprovalCancelled"}

const maxApprovalsListed = 50

type taskRec struct {
	Task, Grant, Owner, Payee, PaymentID string
	Height                               int64
}

func (ix *index) applyTask(e events.Event) {
	task := e.Attrs["task"]
	if _, ok := parseTask(task); !ok {
		return
	}
	if e.Type != "ApprovalRequested" {
		if appr, ok := ix.taskOf[task]; ok {
			ix.dropTask(appr, task)
		}
		return
	}
	appr := e.Attrs["approver"]
	if !validAddress(appr) {
		return
	}
	m := ix.tasks[appr]
	if m == nil {
		m = map[string]*taskRec{}
		ix.tasks[appr] = m
	}
	m[task] = &taskRec{Task: task, Grant: e.Attrs["grant"], Owner: e.Attrs["owner"], Payee: e.Attrs["payee"], PaymentID: e.Attrs["paymentId"], Height: e.Height}
	ix.taskOf[task] = appr
}

func (ix *index) dropTask(appr, task string) {
	if m := ix.tasks[appr]; m != nil {
		delete(m, task)
		if len(m) == 0 {
			delete(ix.tasks, appr)
		}
	}
	delete(ix.taskOf, task)
}

type approvalOut struct {
	Task      string `json:"task"`
	Grant     string `json:"grant"`
	Owner     string `json:"owner"`
	Agent     string `json:"agent"`
	Payee     string `json:"payee"`
	Amount    int64  `json:"amount"`
	PaymentID string `json:"paymentId"`
	Deadline  int64  `json:"deadline"`
	Height    int64  `json:"height"`
}

func (s *Server) apiApprovals(w http.ResponseWriter, r *http.Request) {
	appr := r.URL.Query().Get("approver")
	if !validAddress(appr) {
		badRequest(w, "approver must be a g1 address")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	bz, err := s.cachedList(ctx, "approvals:"+appr, func() (any, error) { return s.approvals(ctx, appr) })
	if err != nil {
		s.chainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, bz)
}

func (s *Server) approvals(ctx context.Context, appr string) (any, error) {
	ix := s.api.tasksIdx
	ix.mu.Lock()
	err := ix.refresh(ctx, s)
	recs := make([]taskRec, 0, len(ix.tasks[appr]))
	for _, t := range ix.tasks[appr] {
		recs = append(recs, *t)
	}
	ix.mu.Unlock()
	if err != nil {
		return nil, err
	}
	slices.SortFunc(recs, func(a, b taskRec) int {
		if c := cmp.Compare(b.Height, a.Height); c != 0 {
			return c
		}
		return cmp.Compare(a.Task, b.Task)
	})
	out := struct {
		Approver  string        `json:"approver"`
		Approvals []approvalOut `json:"approvals"`
		Truncated bool          `json:"truncated,omitempty"`
	}{Approver: appr, Approvals: []approvalOut{}}
	if len(recs) > maxApprovalsListed {
		recs, out.Truncated = recs[:maxApprovalsListed], true
	}
	now := s.cfg.Now()
	for _, rec := range recs {
		raw, err := s.chain.QEvalCall(ctx, s.cfg.Escrow, "GetTaskStatus", rec.Task)
		if err != nil {
			return nil, err
		}
		var ts taskStatus
		if emptyJSON(raw) || json.Unmarshal([]byte(raw), &ts) != nil || ts.ID != rec.Task {
			s.settleTask(appr, rec.Task)
			continue
		}
		g := ts.Metadata.Gno
		if ts.Status.State != "TASK_STATE_INPUT_REQUIRED" || !now.Add(deadlineMargin).Before(time.Unix(g.Deadline, 0)) {
			s.settleTask(appr, rec.Task)
			continue
		}
		out.Approvals = append(out.Approvals, approvalOut{
			Task: rec.Task, Grant: ts.ContextID, Owner: rec.Owner, Agent: g.Client, Payee: g.Payee,
			Amount: g.Amount, PaymentID: g.PaymentID, Deadline: g.Deadline, Height: rec.Height,
		})
	}
	return out, nil
}

// settleTask forgets a task the chain shows decided, expired or gone: none
// of those turns pending again.
func (s *Server) settleTask(appr, task string) {
	ix := s.api.tasksIdx
	ix.mu.Lock()
	ix.dropTask(appr, task)
	ix.mu.Unlock()
}
