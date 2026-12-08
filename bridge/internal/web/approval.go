package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Approval page states.
const (
	statePending   = "pending"
	stateApproved  = "approved"
	stateRejected  = "rejected"
	stateExpired   = "expired"
	stateCancelled = "cancelled"
	stateNotFound  = "notfound"
	stateError     = "error"
)

// deadlineMargin treats a request as expired slightly before its deadline:
// an Approve sent in the last seconds lands after it and only expires the
// request, so the page never offers a tx that cannot succeed.
const deadlineMargin = 5 * time.Second

// maxTaskID bounds "<root>.<paymentID>.<seq>": two uint64s and a ≤64-byte
// payment id.
const maxTaskID = 20 + 1 + 64 + 1 + 20

type approvalView struct {
	Title   string
	Refresh int
	State   string
	Label   string
	Note    string

	Grant, Task, PaymentID   string
	Agent, Payee, Approver   string
	Owner                    string
	AmountGNOT, AmountUgnot  string
	DeadlineUTC, DeadlineRel string
	Escrow                   string

	// Set only while pending; AppURL only with the web app.
	ApproveURL, RejectURL, AppURL string

	TaskURL string
}

// validGrant accepts a canonical uint64 grant id.
func validGrant(s string) bool {
	if len(s) == 0 || len(s) > 20 {
		return false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatUint(n, 10) == s
}

// parseTask checks an approval task id "<root>.<paymentID>.<seq>" the way
// r/behalf parses it, with the payment id in r/behalf's token charset.
func parseTask(id string) (root string, ok bool) {
	if len(id) > maxTaskID {
		return "", false
	}
	i, j := strings.IndexByte(id, '.'), strings.LastIndexByte(id, '.')
	if i <= 0 || j <= i+1 || !validGrant(id[:i]) {
		return "", false
	}
	if seq := id[j+1:]; seq == "" || !canonicalUint(seq) {
		return "", false
	}
	pid := id[i+1 : j]
	if len(pid) > 64 {
		return "", false
	}
	for k := 0; k < len(pid); k++ {
		c := pid[k]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == ':' || c == '-') {
			return "", false
		}
	}
	return id[:i], true
}

func canonicalUint(s string) bool {
	n, err := strconv.ParseUint(s, 10, 64)
	return err == nil && strconv.FormatUint(n, 10) == s
}

// taskStatus is the part of r/behalf GetTaskStatus JSON the page shows.
type taskStatus struct {
	ID        string `json:"id"`
	ContextID string `json:"contextId"`
	Status    struct {
		State   string `json:"state"`
		Message string `json:"message"`
	} `json:"status"`
	Metadata struct {
		Gno struct {
			Client    string `json:"client"`
			PaymentID string `json:"paymentId"`
			Deadline  int64  `json:"deadline"`
			Payee     string `json:"payee"`
			Amount    int64  `json:"amount"`
		} `json:"gno"`
	} `json:"metadata"`
}

type grantInfo struct {
	Owner    string `json:"owner"`
	Approver string `json:"approver"`
}

var errNotFound = errors.New("not found")

func (s *Server) approval(w http.ResponseWriter, r *http.Request) {
	s.securityHeaders(w, s.csp)
	w.Header().Set("Cache-Control", "no-store")
	grant, task := r.PathValue("grant"), r.PathValue("task")
	v := approvalView{Title: "Approval request", State: stateNotFound, Escrow: s.cfg.Escrow}
	root, ok := parseTask(task)
	if !validGrant(grant) || !ok {
		s.finish(w, &v)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	err := s.loadApproval(ctx, grant, task, root, &v)
	switch {
	case errors.Is(err, errNotFound):
		v.State = stateNotFound
	case err != nil:
		s.cfg.Logger.Warn("approval page", "grant", grant, "task", task, "err", err)
		v.State = stateError
	}
	s.finish(w, &v)
}

func (s *Server) finish(w http.ResponseWriter, v *approvalView) {
	status := http.StatusOK
	switch v.State {
	case statePending:
		v.Label = "Waiting for approval"
	case stateApproved:
		v.Label, v.Note = "Approved", "This payment was approved. The agent can now complete it."
	case stateRejected:
		v.Label, v.Note = "Rejected", "This payment was rejected. Its payment id can never be used again."
	case stateExpired:
		v.Label, v.Note = "Expired", "The deadline passed before anyone approved this payment, so it can no longer be approved."
	case stateCancelled:
		v.Label, v.Note = "Withdrawn", "The agent withdrew this approval request."
	case stateError:
		v.Label, v.Note = "Unavailable", "The chain could not be reached. Try again in a moment."
		status = http.StatusBadGateway
	default:
		v.State, v.Label = stateNotFound, "Not found"
		v.Note = "This approval request does not exist or is no longer available. Requests disappear 24 hours after their deadline, and a link to an older request stops working once the agent asks again for the same payment."
		status = http.StatusNotFound
	}
	if v.State != statePending {
		v.ApproveURL, v.RejectURL, v.AppURL = "", "", ""
	}
	s.render(w, "approval", status, v)
}

func (s *Server) loadApproval(ctx context.Context, grant, task, root string, v *approvalView) error {
	raw, err := s.chain.QEvalCall(ctx, s.cfg.Escrow, "GetTaskStatus", task)
	if err != nil {
		return err
	}
	var ts taskStatus
	if strings.TrimSpace(raw) == "{}" {
		return errNotFound
	}
	if err := json.Unmarshal([]byte(raw), &ts); err != nil {
		return err
	}
	if ts.ID != task || ts.ContextID != grant {
		return errNotFound
	}
	g := ts.Metadata.Gno
	v.Grant, v.Task, v.PaymentID = grant, task, g.PaymentID
	v.Agent, v.Payee = g.Client, g.Payee
	v.AmountGNOT, v.AmountUgnot = gnot(g.Amount), strconv.FormatInt(g.Amount, 10)
	dl := time.Unix(g.Deadline, 0).UTC()
	now := s.cfg.Now()
	v.DeadlineUTC = dl.Format("2006-01-02 15:04:05 UTC")
	v.DeadlineRel = relative(dl.Sub(now))
	v.TaskURL = s.gnoweb + s.webPath + ":task/" + task + "/view"
	v.Approver, v.Owner = "unknown", "unknown"
	// root is a canonical uint64 (parseTask): safe to put in the expression.
	if graw, err := s.chain.QEval(ctx, s.cfg.Escrow, "GetGrant("+root+")"); err == nil {
		var gi grantInfo
		if json.Unmarshal([]byte(graw), &gi) == nil && gi.Approver != "" {
			v.Approver, v.Owner = gi.Approver, gi.Owner
		}
	} else if ctx.Err() != nil {
		return err
	}
	switch ts.Status.State {
	case "TASK_STATE_INPUT_REQUIRED":
		if now.Add(deadlineMargin).Before(dl) {
			v.State = statePending
			// Reload no later than the moment the links must disappear.
			v.Refresh = min(20, int(dl.Sub(now.Add(deadlineMargin)).Seconds())) + 1
			q := "&taskID=" + url.QueryEscape(task)
			v.ApproveURL = s.gnoweb + s.webPath + "$help&func=Approve" + q
			v.RejectURL = s.gnoweb + s.webPath + "$help&func=Reject" + q
			if s.cfg.App != nil {
				v.AppURL = "/app/approvals/" + url.PathEscape(task)
			}
		} else {
			v.State = stateExpired
		}
	case "TASK_STATE_COMPLETED":
		v.State = stateApproved
	case "TASK_STATE_REJECTED":
		v.State = stateRejected
	case "TASK_STATE_CANCELED":
		v.State = stateCancelled
		if ts.Status.Message == "expired" {
			v.State = stateExpired
		}
	default:
		return errors.New("unknown task state " + ts.Status.State)
	}
	return nil
}

// gnot formats ugnot as GNOT like r/behalf (a2a.GNOT).
func gnot(ugnot int64) string {
	neg := ugnot < 0
	if neg {
		ugnot = -ugnot
	}
	s := strconv.FormatInt(ugnot/1000000, 10)
	if f := ugnot % 1000000; f != 0 {
		fs := strconv.FormatInt(f, 10)
		s += "." + strings.TrimRight(strings.Repeat("0", 6-len(fs))+fs, "0")
	}
	if neg {
		s = "-" + s
	}
	return s
}

// relative is a coarse "in 5 min" / "5 min ago".
func relative(d time.Duration) string {
	past := d < 0
	if past {
		d = -d
	}
	var s string
	switch {
	case d < time.Minute:
		s = strconv.Itoa(int(d.Seconds())) + " s"
	case d < time.Hour:
		s = strconv.Itoa(int(d.Minutes())) + " min"
	case d < 48*time.Hour:
		h := int(d.Hours())
		s = strconv.Itoa(h) + " h"
		if m := int(d.Minutes()) - h*60; m > 0 {
			s += " " + strconv.Itoa(m) + " min"
		}
	default:
		s = strconv.Itoa(int(d.Hours()/24)) + " days"
	}
	if past {
		return s + " ago"
	}
	return "in " + s
}
