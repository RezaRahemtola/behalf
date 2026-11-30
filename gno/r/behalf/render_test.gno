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

func TestRender(cur realm, t *testing.T) {
	ag := testutils.TestAddress("r-ag1")
	root := openFor(cur, ag, "account", rules(";max=500;approve_above=100;period_budget=800"), 1000)
	gs := strconv.FormatUint(root, 10)
	id := hid(t, auth(cur, ag, root, payee.String(), 60, "rd-1"))
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "rd-2"))
	auth(cur, ag, root, other.String(), 5, "rd-3")

	contains(t, Render(""), "# Behalf", "Grants: ", "Holds: ", "Pending approvals: ")

	d := Render("grant/" + gs)
	contains(t, d,
		"# Grant "+gs, "Owner: "+owner.String(), "Agent: "+ag.String(), "Key type: account",
		"Approver: "+owner.String(), "Revoked: false", "Expires: never",
		"`[----------] 0.00006/0.001 GNOT`", "Per day: `[----------] 0.00006/0.0008 GNOT`",
		"## Children", "## Open holds", "receipt.json", "rd-1",
		"| denied | payee_not_allowed |", "approval_requested", "authorized",
	)
	hid(t, auth(cur, ag, root, payee.String(), 100, "rd-4"))
	contains(t, Render("grant/"+gs), "`[#---------] 0.00016/0.001 GNOT`")

	a := Render("grant/" + gs + "/approvals")
	contains(t, a, "## Task "+task, "rd-2",
		"[Approve](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0$help&func=Approve&taskID="+task+")",
		"$help&func=Reject&taskID="+task)

	rc := Render("hold/" + strconv.FormatUint(id, 10) + "/receipt.json")
	uassert.Equal(t, `{"payment_id":"`+strconv.FormatUint(id, 10)+`","reference":"rd-1","status":"held","amount":60,"payee":"`+
		payee.String()+`","grant":`+gs+`,"iat":`+strconv.FormatInt(now(), 10)+`,"psp_confirmation_id":""}`, rc)

	contains(t, Render("task/"+task), `"state":"TASK_STATE_INPUT_REQUIRED"`)

	for _, p := range []string{"nope", "grant/999999", "grant/x", "hold/999999/receipt.json", "task/t-nope", "grant/" + gs + "/x"} {
		uassert.Equal(t, "not found", Render(p))
	}
	contains(t, Render("grant/"+gs+"/approvals"), "Task "+task)
	uassert.Equal(t, "ok", approve(cur, owner, task))
	contains(t, Render("grant/"+gs+"/approvals"), "None.")
}

func TestRenderChildren(cur realm, t *testing.T) {
	ag := testutils.TestAddress("r-ag2")
	k := testutils.TestAddress("r-k2")
	root := openFor(cur, ag, "account", rules(";sub_max=500"), 1000)
	c := delegate(cur, ag, root, k, "budget=100;payees="+payee.String())
	contains(t, Render("grant/"+strconv.FormatUint(root, 10)),
		"[Grant "+strconv.FormatUint(c, 10)+"](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0:grant/"+strconv.FormatUint(c, 10)+")")
	contains(t, Render("grant/"+strconv.FormatUint(c, 10)), "Parent: ["+strconv.FormatUint(root, 10)+"]")
}

func TestGnotFormat(t *testing.T) {
	uassert.Equal(t, "0", gnot(0))
	uassert.Equal(t, "6", gnot(6000000))
	uassert.Equal(t, "1.5", gnot(1500000))
	uassert.Equal(t, "0.000001", gnot(1))
	uassert.Equal(t, "`[######----] 6/10 GNOT`", bar(6000000, 10000000))
	uassert.Equal(t, "`[##########] 12/10 GNOT`", bar(12000000, 10000000))
}

func TestRenderPendingExcludesExpired(cur realm, t *testing.T) {
	// past every earlier test's deadline (holds and approvals are <= 30 days)
	setNow(now() + 31*24*3600)
	ag := testutils.TestAddress("r-ag3")
	root := openFor(cur, ag, "account", rules(";max=500;approve_above=100"), 1000)
	contains(t, Render(""), "Pending approvals: 0\n")
	taskOf(t, auth(cur, ag, root, payee.String(), 300, "rp-1"))
	contains(t, Render(""), "Pending approvals: 1\n")
	setNow(now() + 3600)
	contains(t, Render(""), "Pending approvals: 0\n")
	uassert.True(t, pending.Size() >= 1)
}
