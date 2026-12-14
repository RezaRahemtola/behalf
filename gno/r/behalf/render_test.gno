package behalf

import (
	"strconv"
	"strings"
	"testing"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
)

func contains(t *testing.T, s string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			t.Errorf("missing %q in:\n%s", sub, s)
		}
	}
}

const web = "/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"

func short(a address) string {
	s := a.String()
	return "[" + s[:6] + "…" + s[len(s)-4:] + "](/u/" + s + ")"
}

func TestRender(cur realm, t *testing.T) {
	ag := testutils.TestAddress("r-ag1")
	root := openFor(cur, ag, "account", rules(";max=500;approve_above=100;period_budget=800"), 1000)
	gs := strconv.FormatUint(root, 10)
	id := hid(t, auth(cur, ag, root, payee.String(), 60, "rd-1"))
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "rd-2"))
	auth(cur, ag, root, other.String(), 5, "rd-3")

	contains(t, Render(""), "# Behalf", "Grants: ", "Holds: ", "Pending approvals: ",
		"[Agent registry](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0)",
		"[inference](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0)",
		"| ["+gs+"]("+web+":grant/"+gs+") |  | "+short(owner)+" | "+short(ag)+" | 0.00006 / 0.001 | active |")

	d := Render("grant/" + gs)
	contains(t, d,
		"# Grant "+gs, "Status: **active**", "Owner: "+owner.String(), "Agent: "+ag.String()+" (account key) · [track record](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0:"+ag.String()+")",
		"Approver: "+owner.String(), "Expires: never", "Raw JSON: `GetGrant("+gs+")`",
		"## Rules", "- Budget: 0.001 GNOT in total\n", "- Per day: 0.0008 GNOT\n", "- Max per payment: 0.0005 GNOT\n",
		"- Approval needed above: 0.0001 GNOT\n", "- Child grants: not allowed\n", "- Payees:\n  - "+short(payee)+"\n",
		"`[----------] 0.00006/0.001 GNOT`", "Per day: `[----------] 0.00006/0.0008 GNOT`",
		"[Pending approvals]("+web+":grant/"+gs+"/approvals): 1\n",
		"## Children", "## Open holds",
		"| [`rd-1`]("+web+":hold/"+id+"/receipt) | "+short(payee)+" | 0.00006 | ",
		"| denied (payee not allowed) | "+short(other)+" | 0.000005 | rd\\-3 |",
		"| approval requested | "+short(payee)+" | 0.0003 | rd\\-2 |", "| authorized | ",
	)
	hid(t, auth(cur, ag, root, payee.String(), 100, "rd-4"))
	contains(t, Render("grant/"+gs), "`[#---------] 0.00016/0.001 GNOT`")

	a := Render("grant/" + gs + "/approvals")
	contains(t, a, "# Pending approvals for grant ["+gs+"]",
		"**Who can approve:** "+owner.String()+", signing directly", "**Agent:** "+ag.String(),
		"## Task `"+task+"`", "Pay **0.0003 GNOT** to "+short(payee), "Payment id: `rd-2`", "Deadline: 20",
		"[Task page]("+web+":task/"+task+"/view) · [raw JSON]("+web+":task/"+task+")",
		"[Approve]("+web+"$help&func=Approve&taskID="+task+")",
		"$help&func=Reject&taskID="+task)

	uassert.Equal(t, gs+"/rd-1", id)
	rc := Render("hold/" + id + "/receipt.json")
	uassert.Equal(t, `{"payment_id":"`+id+`","reference":"rd-1","status":"held","amount":60,"payee":"`+
		payee.String()+`","grant":`+gs+`,"iat":`+strconv.FormatInt(now(), 10)+`,"psp_confirmation_id":""}`, rc)
	contains(t, Render("hold/"+id+"/receipt"), "# Payment receipt `"+id+"`", "| status | **held** |",
		"| amount | 0.00006 GNOT |", "| payee | "+short(payee)+" |", "| grant | ["+gs+"]("+web+":grant/"+gs+") |",
		"| payment id | `rd-1` |", "| deadline | 20", "[Raw JSON]("+web+":hold/"+id+"/receipt.json)")

	tj := Render("task/" + task)
	contains(t, tj, `"state":"TASK_STATE_INPUT_REQUIRED"`, `"contextId":"`+gs+`"`,
		`"deadline":`, `,"payee":"`+payee.String()+`","amount":300}}}`)
	uassert.Equal(t, GetTaskStatus(task), tj)
	tv := Render("task/" + task + "/view")
	contains(t, tv, "| state | **input required** |", "| context | "+gs+" |", "Pay **0.0003 GNOT** to "+short(payee),
		"Grant: ["+gs+"]", "[Approve]("+web+"$help&func=Approve&taskID="+task+")",
		"[raw JSON]("+web+":task/"+task+")", "[Pending approvals]("+web+":grant/"+gs+"/approvals)")

	for _, p := range []string{"nope", "grant/999999", "grant/x", "hold/999999/receipt.json", "hold/999999/x/receipt.json",
		"hold/999999/x/receipt", "hold/" + id, "task/t-nope", "task/t-nope/view", "task/" + task + "/x", "grant/" + gs + "/x"} {
		uassert.Equal(t, "not found", Render(p))
	}
	contains(t, Render("grant/"+gs+"/approvals"), "Task `"+task+"`")
	uassert.Equal(t, "ok", approve(cur, owner, task))
	contains(t, Render("grant/"+gs+"/approvals"), "None.")
	tv = Render("task/" + task + "/view")
	contains(t, tv, "| state | **completed** |")
	uassert.False(t, strings.Contains(tv, "func=Approve"), tv)
}

func TestRenderEscapes(t *testing.T) {
	uassert.Equal(t, "[…\\/inference\\/v0](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0)",
		who("gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0"))
	uassert.Equal(t, "[gno\\.land\\/r\\/test\\/seller](/r/test/seller)", who("gno.land/r/test/seller"))
	uassert.Equal(t, "gno\\.land\\/r\\/X\\]\\(y\\)", who("gno.land/r/X](y)"))
	uassert.Equal(t, "\\[x\\]\\(javascript\\:1\\)", who("[x](javascript:1)"))
	uassert.Equal(t, "`a'b`", code("a`b"))
	uassert.Equal(t, "", code(""))
}

func TestRenderChildren(cur realm, t *testing.T) {
	ag := testutils.TestAddress("r-ag2")
	k := testutils.TestAddress("r-k2")
	root := openFor(cur, ag, "account", rules(";sub_max=500"), 1000)
	rs := strconv.FormatUint(root, 10)
	c := delegate(cur, ag, root, k, "budget=100;payees="+payee.String())
	cs := strconv.FormatUint(c, 10)
	hid(t, auth(cur, k, c, payee.String(), 7, "rc-1"))
	contains(t, Render("grant/"+rs),
		"- Child grants: budget up to 0.0005 GNOT each\n",
		"| ["+cs+"]("+web+":grant/"+cs+") | "+short(k)+" | 0.000007 / 0.0001 | 1 | active |",
		"held 0.000007 (incl. child grants)")
	contains(t, Render("grant/"+cs), "Parent: grant ["+rs+"]("+web+":grant/"+rs+")")
	contains(t, Render(""), "| ["+cs+"]("+web+":grant/"+cs+") | ["+rs+"]("+web+":grant/"+rs+") | ")
	testing.SetRealm(testing.NewUserRealm(owner))
	RevokeGrant(cross(cur), root)
	contains(t, Render("grant/"+rs), "| 1 | revoked |", "Status: **revoked**")
}

func TestRenderOverviewCap(cur realm, t *testing.T) {
	for i := 0; i < grantLines+1; i++ {
		openFor(cur, testutils.TestAddress("r-cap"+strconv.Itoa(i)), "account", rules(""), 1000)
	}
	o := Render("")
	uassert.Equal(t, grantLines, strings.Count(o, " | active |")+strings.Count(o, " | revoked |")+strings.Count(o, " | expired |"))
	contains(t, o, "Showing the "+strconv.Itoa(grantLines)+" newest of "+u64(lastID)+" grants",
		"["+u64(lastID)+"]("+web+":grant/"+u64(lastID)+")")
	uassert.False(t, strings.Contains(o, "["+u64(lastID-uint64(grantLines))+"]("), o)
}

func TestGnotFormat(t *testing.T) {
	uassert.Equal(t, "`[######----] 6/10 GNOT`", bar(6000000, 10000000))
	uassert.Equal(t, "`[##########] 12/10 GNOT`", bar(12000000, 10000000))
	uassert.Equal(t, "`[----------] 0/1 GNOT`", bar(0, 1000000))
}

func TestRenderPendingCounter(cur realm, t *testing.T) {
	t0 := now()
	ag := testutils.TestAddress("r-ag3")
	root := openFor(cur, ag, "account", rules(";max=500;approve_above=100"), 1000)
	c := pendingCount
	uassert.Equal(t, pendingAll(), c)
	contains(t, Render(""), "Pending approvals: "+strconv.Itoa(c)+"\n")
	t1 := taskOf(t, auth(cur, ag, root, payee.String(), 300, "rp-1"))
	t2 := taskOf(t, auth(cur, ag, root, payee.String(), 300, "rp-2"))
	t3 := taskOf(t, auth(cur, ag, root, payee.String(), 300, "rp-3"))
	taskOf(t, auth(cur, ag, root, payee.String(), 300, "rp-4"))
	contains(t, Render(""), "Pending approvals: "+strconv.Itoa(c+4)+"\n")
	uassert.Equal(t, "ok", approve(cur, owner, t1))
	uassert.Equal(t, "ok", reject(cur, owner, t2))
	testing.SetRealm(testing.NewUserRealm(ag))
	uassert.Equal(t, "ok", CancelTask(cross(cur), t3))
	uassert.Equal(t, c+1, pendingCount)
	// an expired request counts until something expires it
	setNow(t0 + 3600)
	contains(t, Render(""), "Pending approvals: "+strconv.Itoa(c+1)+"\n")
	uassert.Equal(t, "expired", auth(cur, ag, root, payee.String(), 300, "rp-4"))
	contains(t, Render(""), "Pending approvals: "+strconv.Itoa(c)+"\n")
	uassert.Equal(t, pendingAll(), pendingCount)
	setNow(t0)
}

func TestRenderOpenHoldsCap(cur realm, t *testing.T) {
	ag := testutils.TestAddress("r-ag4")
	root := openFor(cur, ag, "account", rules(""), 1000)
	gs := strconv.FormatUint(root, 10)
	pid := func(i int) string {
		if i < 10 {
			return "oh-0" + strconv.Itoa(i)
		}
		return "oh-" + strconv.Itoa(i)
	}
	for i := 0; i < openHoldLines+3; i++ {
		hid(t, auth(cur, ag, root, payee.String(), 1, pid(i)))
	}
	// settled holds in the root's range are skipped
	uassert.Equal(t, "ok", capture(cur, payee, gs+"/"+pid(0)))
	row := func(i int) string { return "hold/" + gs + "/" + pid(i) + "/receipt)" }
	d := Render("grant/" + gs)
	contains(t, d, "… 2 more")
	uassert.False(t, strings.Contains(d, row(0)), d)
	listed := 0
	for i := 1; i < openHoldLines+3; i++ {
		if strings.Contains(d, row(i)) {
			listed++
		}
	}
	uassert.Equal(t, openHoldLines, listed)
	uassert.Equal(t, openHoldLines+2, getGrant(root).OpenHolds)
	contains(t, Render("hold/"+gs+"/"+pid(0)+"/receipt.json"), `"status":"captured"`)
}

func TestRenderChildOpenHolds(cur realm, t *testing.T) {
	ag := testutils.TestAddress("r-ag5")
	k := testutils.TestAddress("r-k5")
	root := openFor(cur, ag, "account", rules(";sub_max=500"), 1000)
	c := delegate(cur, ag, root, k, "budget=100;payees="+payee.String())
	hid(t, auth(cur, ag, root, payee.String(), 1, "ch-root"))
	hid(t, auth(cur, k, c, payee.String(), 1, "ch-kid"))
	d := Render("grant/" + strconv.FormatUint(c, 10))
	contains(t, d, "ch-kid")
	uassert.False(t, strings.Contains(d, "ch-root"), d)
	d = Render("grant/" + strconv.FormatUint(root, 10))
	contains(t, d, "ch-root")
	uassert.False(t, strings.Contains(d, "[`ch-kid`]"), d)
}

func TestRenderRecent(cur realm, t *testing.T) {
	ag := testutils.TestAddress("r-ag6")
	root := openFor(cur, ag, "account", rules(""), 1000)
	for i := 0; i < recentSize+2; i++ {
		auth(cur, ag, root, other.String(), 1, "rr-"+strconv.Itoa(i))
	}
	d := Render("grant/" + strconv.FormatUint(root, 10))
	uassert.Equal(t, recentSize, strings.Count(d, "| denied (payee not allowed) |"))
	contains(t, d, "| rr\\-2 |", "| rr\\-9 |")
	uassert.False(t, strings.Contains(d, "| rr\\-1 |"), d)
	uassert.True(t, strings.Index(d, "| rr\\-9 |") < strings.Index(d, "| rr\\-2 |"), d)
}
