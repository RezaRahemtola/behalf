package behalf

import (
	"strconv"
	"strings"
	"time"

	"gno.land/p/moul/txlink/v0"
	"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0"
)

const (
	openHoldLines = 20 // open holds listed per grant
	// openHoldScan bounds the holds a grant page visits: the root's range
	// also holds settled holds and every descendant's holds.
	openHoldScan = 128
)

func Render(path string) string {
	parts := strings.Split(path, "/")
	switch {
	case path == "":
		return renderOverview()
	case len(parts) == 2 && parts[0] == "grant":
		if g := grantArg(parts[1]); g != nil {
			return renderGrant(g)
		}
	case len(parts) == 3 && parts[0] == "grant" && parts[2] == "approvals":
		if g := grantArg(parts[1]); g != nil {
			return renderApprovals(g)
		}
	case len(parts) == 4 && parts[0] == "hold" && parts[3] == "receipt.json":
		key := parts[1] + "/" + parts[2]
		if h := getHold(key); h != nil {
			return receiptJSON(key, h)
		}
	case len(parts) == 2 && parts[0] == "task":
		if t, ok := tasks.Get(parts[1]); ok {
			return t.JSON()
		}
	}
	return "not found"
}

func grantArg(s string) *Grant {
	id, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return nil
	}
	return getGrant(id)
}

func realmLink(sub string) string {
	return "/r/" + strings.TrimPrefix(agents.BehalfPath, "gno.land/r/") + ":" + sub
}

func u64(v uint64) string { return strconv.FormatUint(v, 10) }

// gnot formats ugnot as GNOT without trailing zeros.
func gnot(v int64) string {
	neg := v < 0
	if neg {
		v = -v
	}
	s := strconv.FormatInt(v/1000000, 10)
	if f := v % 1000000; f != 0 {
		fs := strconv.FormatInt(f, 10)
		fs = strings.Repeat("0", 6-len(fs)) + fs
		s += "." + strings.TrimRight(fs, "0")
	}
	if neg {
		s = "-" + s
	}
	return s
}

func bar(used, total int64) string {
	const width = 10
	n := 0
	if total > 0 && used > 0 {
		n = int(used * width / total)
		if used >= total || n > width {
			n = width
		}
	}
	return "`[" + strings.Repeat("#", n) + strings.Repeat("-", width-n) + "] " + gnot(used) + "/" + gnot(total) + " GNOT`"
}

// cell makes s safe inside a markdown table cell.
func cell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "\r", " ")
}

func when(ts int64) string {
	if ts == 0 {
		return "never"
	}
	return time.Unix(ts, 0).UTC().Format("2006-01-02 15:04:05 UTC")
}

func renderOverview() string {
	var b strings.Builder
	b.WriteString("# Behalf\n\n")
	b.WriteString("Owners deposit GNOT into grants that let an AI agent pay on their behalf.\n")
	b.WriteString("Every payment is checked on-chain against the grant's budget, payees, limits and expiry.\n")
	b.WriteString("Payments above the approval threshold wait for a human approver.\n\n")
	b.WriteString("- Grants: " + u64(lastID) + "\n")
	b.WriteString("- Holds: " + u64(holdCount) + "\n")
	b.WriteString("- Pending approvals: " + strconv.Itoa(pendingCount) + "\n")
	return b.String()
}

func renderGrant(g *Grant) string {
	var b strings.Builder
	now := time.Now().Unix()
	b.WriteString("# Grant " + u64(g.ID) + "\n\n")
	if g.Parent != 0 {
		b.WriteString("- Parent: [" + u64(g.Parent) + "](" + realmLink("grant/"+u64(g.Parent)) + ")\n")
	}
	b.WriteString("- Owner: " + g.Owner.String() + "\n")
	b.WriteString("- Agent: " + g.Agent.String() + "\n")
	b.WriteString("- Key type: " + g.KeyType + "\n")
	b.WriteString("- Approver: " + g.Approver.String() + "\n")
	b.WriteString("- Expires: " + when(g.Rules.Expires) + "\n")
	b.WriteString("- Revoked: " + strconv.FormatBool(effectivelyRevoked(g)) + "\n")
	b.WriteString("- Rules: `" + g.Rules.String() + "`\n")
	if g.Parent == 0 {
		b.WriteString("- Deposit: " + gnot(g.Deposit) + " GNOT, paid " + gnot(g.Paid) + ", held " + gnot(g.Held) + "\n")
	}
	b.WriteString("\n## Budget\n\n")
	b.WriteString("- Total: " + bar(g.Counters.Spent, g.Rules.Budget) + "\n")
	if g.Rules.PeriodBudget > 0 {
		c := g.Counters.Roll(g.Rules, now)
		b.WriteString("- Per " + g.Rules.Period + ": " + bar(c.PeriodSpent, g.Rules.PeriodBudget) + "\n")
	}
	b.WriteString("- [Pending approvals](" + realmLink("grant/"+u64(g.ID)+"/approvals") + ")\n")

	b.WriteString("\n## Children\n\n")
	if len(g.Children) == 0 {
		b.WriteString("None.\n")
	}
	for _, c := range g.Children {
		b.WriteString("- [Grant " + u64(c) + "](" + realmLink("grant/"+u64(c)) + ")\n")
	}

	b.WriteString("\n## Open holds\n\n")
	n, visited := 0, 0
	holds.Iterate(rootLo(g.Root), rootHi(g.Root), func(k string, v any) bool {
		visited++
		h := v.(*Hold)
		if h.GrantID != g.ID || h.State != stateHeld {
			return visited >= openHoldScan
		}
		if n == 0 {
			b.WriteString("| hold | payee | amount | paymentId | deadline |\n|---|---|---|---|---|\n")
		}
		n++
		b.WriteString("| [" + k + "](" + realmLink("hold/"+k+"/receipt.json") + ") | " +
			cell(h.Payee) + " | " + gnot(h.Amount) + " | " + cell(h.PaymentID) + " | " + when(h.Deadline) + " |\n")
		return n >= openHoldLines || visited >= openHoldScan
	})
	// The counter, not the scan, says what is missing: a scan cut short by
	// openHoldScan still reports every unlisted open hold.
	if g.OpenHolds == 0 {
		b.WriteString("None.\n")
	} else if more := g.OpenHolds - n; more > 0 {
		b.WriteString("\n… " + strconv.Itoa(more) + " more\n")
	}

	b.WriteString("\n## Activity\n\n")
	entries := lastLog(g.ID, recentSize)
	if len(entries) == 0 {
		b.WriteString("None.\n")
	} else {
		b.WriteString("| at | kind | reason | payee | amount | paymentId |\n|---|---|---|---|---|---|\n")
		for _, e := range entries {
			b.WriteString("| " + when(e.At) + " | " + cell(e.Kind) + " | " + cell(e.Reason) + " | " +
				cell(e.Payee) + " | " + gnot(e.Amount) + " | " + cell(e.PaymentID) + " |\n")
		}
	}
	return b.String()
}

func renderApprovals(g *Grant) string {
	var b strings.Builder
	now := time.Now().Unix()
	b.WriteString("# Pending approvals for [grant " + u64(g.ID) + "](" + realmLink("grant/"+u64(g.ID)) + ")\n\n")
	n := 0
	prefix := idKey(g.ID) + "/"
	pending.Iterate(prefix, idKey(g.ID)+"0", func(_ string, v any) bool {
		p := getPre(v.(string))
		n++
		b.WriteString("## Task " + cell(p.TaskID) + "\n\n")
		b.WriteString("- Pay " + gnot(p.Amount) + " GNOT to " + cell(p.Payee) + "\n")
		b.WriteString("- Payment id: " + cell(p.PaymentID) + "\n")
		b.WriteString("- Deadline: " + when(p.Deadline) + "\n")
		if now >= p.Deadline {
			b.WriteString("- Expired\n\n")
			return false
		}
		b.WriteString("- [Approve](" + txlink.Call("Approve", "taskID", p.TaskID) + ") · [Reject](" +
			txlink.Call("Reject", "taskID", p.TaskID) + ")\n\n")
		return false
	})
	if n == 0 {
		b.WriteString("None.\n")
	}
	return b.String()
}

// receiptJSON renders an AP2 payment-receipt-shaped view of a hold. Hold
// strings are validated at Authorize to need no JSON escaping.
func receiptJSON(key string, h *Hold) string {
	return `{"payment_id":"` + key +
		`","reference":"` + h.PaymentID +
		`","status":"` + h.State +
		`","amount":` + strconv.FormatInt(h.Amount, 10) +
		`,"payee":"` + h.Payee +
		`","grant":` + u64(h.GrantID) +
		`,"iat":` + strconv.FormatInt(h.At, 10) +
		`,"psp_confirmation_id":""}`
}
