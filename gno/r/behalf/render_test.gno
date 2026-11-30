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

	uassert.Equal(t, gs+"/rd-1", id)
	rc := Render("hold/" + id + "/receipt.json")
	uassert.Equal(t, `{"payment_id":"`+id+`","reference":"rd-1","status":"held","amount":60,"payee":"`+
		payee.String()+`","grant":`+gs+`,"iat":`+strconv.FormatInt(now(), 10)+`,"psp_confirmation_id":""}`, rc)

	contains(t, Render("task/"+task), `"state":"TASK_STATE_INPUT_REQUIRED"`)

	for _, p := range []string{"nope", "grant/999999", "grant/x", "hold/999999/receipt.json", "hold/999999/x/receipt.json", "hold/" + id, "task/t-nope", "grant/" + gs + "/x"} {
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

func TestRenderPendingCounter(cur realm, t *testing.T) {
	t0 := now()
	ag := testutils.TestAddress("r-ag3")
	root := openFor(cur, ag, "account", rules(";max=500;approve_above=100"), 1000)
	c := pendingCount
	uassert.Equal(t, pending.Size(), c)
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
	uassert.Equal(t, pending.Size(), pendingCount)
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
	row := func(i int) string { return "hold/" + gs + "/" + pid(i) + "/receipt.json" }
	d := Render("grant/" + gs)
	contains(t, d, row(1), row(openHoldLines), "… 2 more")
	uassert.False(t, strings.Contains(d, row(0)), d)
	uassert.False(t, strings.Contains(d, row(openHoldLines+1)), d)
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
	uassert.False(t, strings.Contains(d, "| ch-kid"), d)
}

func TestRenderRecent(cur realm, t *testing.T) {
	ag := testutils.TestAddress("r-ag6")
	root := openFor(cur, ag, "account", rules(""), 1000)
	for i := 0; i < recentSize+2; i++ {
		auth(cur, ag, root, other.String(), 1, "rr-"+strconv.Itoa(i))
	}
	d := Render("grant/" + strconv.FormatUint(root, 10))
	uassert.Equal(t, recentSize, strings.Count(d, "| denied | payee_not_allowed |"))
	contains(t, d, "rr-2 ", "rr-9 ")
	uassert.False(t, strings.Contains(d, "rr-1 "), d)
	uassert.True(t, strings.Index(d, "rr-9 ") < strings.Index(d, "rr-2 "), d)
}
