package behalf

import (
	"chain"
	"strconv"
	"strings"
	"testing"
	"time"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
	"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0"
)

const shop = "gno.land/r/test/shop"

func now() int64 { return time.Now().Unix() }

// setNow moves block time; SetContext drops the current realm, so callers
// must SetRealm afterwards.
func setNow(ts int64) {
	ctx := testing.GetContext()
	ctx.Time = time.Unix(ts, 0)
	testing.SetContext(ctx)
}

func openFor(cur realm, ag address, keyType, c string, deposit int64) uint64 {
	testing.SetRealm(testing.NewUserRealm(owner))
	fund(cur, deposit)
	return OpenGrant(cross(cur), ag, keyType, c, "", 0)
}

func delegate(cur realm, as address, parent uint64, child address, c string) uint64 {
	testing.SetRealm(testing.NewUserRealm(as))
	return DelegateGrant(cross(cur), parent, child, "account", c)
}

func auth(cur realm, as address, gid uint64, to string, amt int64, pid string) string {
	testing.SetRealm(testing.NewUserRealm(as))
	return Authorize(cross(cur), gid, to, amt, pid, now()+3600, "")
}

func hid(t *testing.T, r string) string {
	if !strings.HasPrefix(r, "ok:") {
		t.Fatalf("want ok:<key>, got %s", r)
	}
	return r[3:]
}

func capture(cur realm, as address, id string) string {
	testing.SetRealm(testing.NewUserRealm(as))
	return Capture(cross(cur), id)
}

func spent(id uint64) int64 { return getGrant(id).Counters().Spent }

func TestHoldCaptureAddressPayee(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag1")
	root := openFor(cur, ag, "account", rules(""), 1000)
	r := auth(cur, ag, root, payee.String(), 300, "pay-1")
	id := hid(t, r)
	g := getGrant(root)
	uassert.Equal(t, int64(300), g.Held)
	uassert.Equal(t, int64(300), g.Counters().Spent)
	uassert.Equal(t, 1, g.Counters().PeriodCount)
	j := GetHold(id)
	uassert.True(t, strings.Contains(j, `"state":"held"`), j)
	uassert.True(t, strings.Contains(j, `"paymentId":"pay-1"`), j)
	uassert.True(t, strings.Contains(j, `"amount":300`), j)
	uassert.Equal(t, "{}", GetHold("999999/x"))

	before, esc := bal(payee), escrow
	uassert.Equal(t, "ok", capture(cur, payee, id))
	uassert.Equal(t, before+300, bal(payee))
	uassert.Equal(t, esc-300, escrow)
	uassert.Equal(t, int64(0), g.Held)
	uassert.Equal(t, int64(300), g.Paid)
	uassert.Equal(t, int64(300), g.Counters().Spent) // capture keeps budget usage
	uassert.True(t, strings.Contains(GetHold(id), `"state":"captured"`))
	uassert.True(t, strings.Contains(agents.Stats(ag.String()), `"captured":1`))

	uassert.Equal(t, "bad_state", capture(cur, payee, id))
	uassert.Equal(t, before+300, bal(payee))
	uassert.Equal(t, "not_found", capture(cur, payee, "999999/x"))
}

func TestHoldCaptureRealmPayee(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag2")
	root := openFor(cur, ag, "account", "budget=1000;payees="+shop, 1000)
	id := hid(t, auth(cur, ag, root, shop, 250, "pay-shop"))

	// a user whose address equals the realm's address is not the realm
	uassert.Equal(t, "unauthorized", capture(cur, chain.PackageAddress(shop), id))
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/test/other"))
	uassert.Equal(t, "unauthorized", Capture(cross(cur), id))

	dest := chain.PackageAddress(shop)
	before := bal(dest)
	testing.SetRealm(testing.NewCodeRealm(shop))
	uassert.Equal(t, "ok", Capture(cross(cur), id))
	uassert.Equal(t, before+250, bal(dest))
	uassert.Equal(t, int64(250), getGrant(root).Paid)
}

func TestHoldWrongCaller(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag3")
	root := openFor(cur, ag, "account", rules(""), 1000)
	id := hid(t, auth(cur, ag, root, payee.String(), 100, "pay-wc"))
	for _, who := range []address{ag, owner, other} {
		uassert.Equal(t, "unauthorized", capture(cur, who, id))
	}
	// payee address through a code realm is not the payee
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/test/proxy"))
	uassert.Equal(t, "unauthorized", Capture(cross(cur), id))
	uassert.True(t, strings.Contains(GetHold(id), `"state":"held"`))
}

func TestHoldChildDebitsAncestors(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag4")
	k1 := testutils.TestAddress("h-k1")
	k2 := testutils.TestAddress("h-k2")
	root := openFor(cur, ag, "account", rules(";sub_max=500"), 1000)
	c1 := delegate(cur, ag, root, k1, "budget=400;sub_max=100;payees="+payee.String())
	gc := delegate(cur, k1, c1, k2, "budget=50;payees="+payee.String())

	id := hid(t, auth(cur, k2, gc, payee.String(), 30, "pay-gc"))
	for _, g := range []uint64{gc, c1, root} {
		uassert.Equal(t, int64(30), spent(g))
		uassert.Equal(t, 1, getGrant(g).Counters().PeriodCount)
	}
	uassert.Equal(t, int64(30), getGrant(root).Held)
	uassert.Equal(t, int64(0), getGrant(gc).Held)

	// leaf budget first, then ancestors as exceeds_parent
	uassert.Equal(t, "budget_exceeded", auth(cur, k2, gc, payee.String(), 21, "pay-gc2"))
	hid(t, auth(cur, ag, root, payee.String(), 670, "pay-root"))
	uassert.Equal(t, "exceeds_parent", auth(cur, k1, c1, payee.String(), 370, "pay-c1x"))
	uassert.Equal(t, int64(30), spent(c1))
	uassert.Equal(t, int64(700), spent(root))

	// capture by payee leaves counters; void releases on every level
	uassert.Equal(t, "ok", capture(cur, payee, id))
	uassert.Equal(t, int64(30), spent(gc))
	uassert.Equal(t, int64(30), getGrant(root).Paid)
	id2 := hid(t, auth(cur, k1, c1, payee.String(), 100, "pay-c1"))
	uassert.Equal(t, int64(130), spent(c1))
	uassert.Equal(t, int64(800), spent(root))
	testing.SetRealm(testing.NewUserRealm(payee))
	uassert.Equal(t, "ok", Void(cross(cur), id2))
	uassert.Equal(t, int64(30), spent(c1))
	uassert.Equal(t, int64(700), spent(root))
	uassert.Equal(t, int64(30), spent(gc))
	uassert.Equal(t, int64(670), getGrant(root).Held)
	uassert.Equal(t, 1, getGrant(c1).Counters().PeriodCount)
	uassert.Equal(t, int64(30), getGrant(c1).Counters().PeriodSpent)
	uassert.Equal(t, 2, getGrant(root).Counters().PeriodCount)
	uassert.Equal(t, int64(700), getGrant(root).Counters().PeriodSpent)
	uassert.True(t, strings.Contains(agents.Stats(k2.String()), `"budget_exceeded":1`))
	uassert.True(t, strings.Contains(agents.Stats(k1.String()), `"exceeds_parent":1`))
	uassert.True(t, strings.Contains(agents.Stats(k1.String()), `"voided":1`))
}

func TestHoldRootFreeFunds(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag5")
	root := openFor(cur, ag, "account", rules(""), 1000)
	testing.SetRealm(testing.NewUserRealm(owner))
	Withdraw(cross(cur), root, 900)
	uassert.Equal(t, "budget_exceeded", auth(cur, ag, root, payee.String(), 101, "pay-ff"))
	hid(t, auth(cur, ag, root, payee.String(), 100, "pay-ff2"))
	uassert.Equal(t, "budget_exceeded", auth(cur, ag, root, payee.String(), 1, "pay-ff3"))
}

func TestHoldRevokedAncestor(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag6")
	k1 := testutils.TestAddress("h-k3")
	k2 := testutils.TestAddress("h-k4")
	root := openFor(cur, ag, "account", rules(";sub_max=500"), 1000)
	c1 := delegate(cur, ag, root, k1, "budget=400;sub_max=100;payees="+payee.String())
	gc := delegate(cur, k1, c1, k2, "budget=50;payees="+payee.String())
	testing.SetRealm(testing.NewUserRealm(ag))
	RevokeGrant(cross(cur), c1)
	uassert.Equal(t, "revoked", auth(cur, k2, gc, payee.String(), 10, "pay-rv"))
	uassert.Equal(t, int64(0), spent(gc))
	uassert.Equal(t, int64(0), getGrant(root).Held)
	uassert.True(t, strings.Contains(agents.Stats(k2.String()), `"revoked":1`))
	// root still usable
	hid(t, auth(cur, ag, root, payee.String(), 10, "pay-rv2"))
}

func TestHoldAncestorNeedsApproval(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag7")
	k1 := testutils.TestAddress("h-k5")
	root := openFor(cur, ag, "account", rules(";max=200;approve_above=100;sub_max=500"), 1000)
	c1 := delegate(cur, ag, root, k1, "budget=300;max=200;payees="+payee.String())
	r := auth(cur, k1, c1, payee.String(), 150, "pay-na")
	uassert.True(t, strings.HasPrefix(r, "needs_approval:"), r)
	uassert.Equal(t, int64(0), spent(c1))
	uassert.Equal(t, int64(0), spent(root))
	uassert.Equal(t, int64(0), getGrant(root).Held)
	r2 := auth(cur, ag, root, payee.String(), 150, "pay-na2")
	uassert.True(t, strings.HasPrefix(r2, "needs_approval:"), r2)
	uassert.NotEqual(t, r, r2)
	uassert.Equal(t, "amount_out_of_range", auth(cur, k1, c1, payee.String(), 201, "pay-na3"))
	// a pending request pins its paymentID to the requested payment
	uassert.Equal(t, "bad_state", auth(cur, k1, c1, payee.String(), 50, "pay-na"))
	uassert.False(t, strings.Contains(agents.Stats(k1.String()), `"needs_approval":1`))
}

func TestHoldVoidRestoresOnce(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag8")
	root := openFor(cur, ag, "account", rules(""), 1000)
	g := getGrant(root)
	id := hid(t, auth(cur, ag, root, payee.String(), 100, "pay-v1"))
	id2 := hid(t, auth(cur, ag, root, payee.String(), 200, "pay-v2"))
	uassert.Equal(t, int64(300), g.Counters().Spent)

	for _, who := range []address{ag, other, owner} {
		testing.SetRealm(testing.NewUserRealm(who))
		uassert.Equal(t, "unauthorized", Void(cross(cur), id))
	}
	testing.SetRealm(testing.NewUserRealm(owner))
	withSession(ag, func() { uassert.Equal(t, "unauthorized", Void(cross(cur), id)) })

	testing.SetRealm(testing.NewUserRealm(payee))
	uassert.Equal(t, "ok", Void(cross(cur), id))
	uassert.Equal(t, int64(200), g.Counters().Spent)
	uassert.Equal(t, int64(200), g.Counters().PeriodSpent)
	uassert.Equal(t, 1, g.Counters().PeriodCount)
	uassert.Equal(t, int64(200), g.Held)
	uassert.Equal(t, "bad_state", Void(cross(cur), id))
	uassert.Equal(t, "bad_state", Capture(cross(cur), id))
	uassert.Equal(t, "bad_state", Reclaim(cross(cur), id))
	uassert.Equal(t, int64(200), g.Counters().Spent)
	uassert.Equal(t, 1, g.Counters().PeriodCount)

	testing.SetRealm(testing.NewUserRealm(payee))
	uassert.Equal(t, "ok", Void(cross(cur), id2))
	uassert.Equal(t, int64(0), g.Counters().Spent)
	uassert.Equal(t, int64(0), g.Counters().PeriodSpent)
	uassert.Equal(t, 0, g.Counters().PeriodCount)
	uassert.Equal(t, int64(0), g.Held)
	uassert.True(t, strings.Contains(GetHold(id2), `"state":"voided"`))
	uassert.True(t, strings.Contains(agents.Stats(ag.String()), `"voided":2`))
	uassert.Equal(t, "not_found", Void(cross(cur), "999999/x"))
}

func TestHoldOwnerReclaims(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag16")
	root := openFor(cur, ag, "account", rules(""), 1000)
	g := getGrant(root)
	t0 := now()
	id := hid(t, auth(cur, ag, root, payee.String(), 100, "pay-or"))
	testing.SetRealm(testing.NewUserRealm(owner))
	uassert.Equal(t, "unauthorized", Void(cross(cur), id))
	uassert.Equal(t, "bad_state", Reclaim(cross(cur), id))
	setNow(t0 + 3600)
	testing.SetRealm(testing.NewUserRealm(owner))
	uassert.Equal(t, "ok", Reclaim(cross(cur), id))
	uassert.Equal(t, int64(0), g.Held)
	uassert.Equal(t, int64(1000), freeFunds(g))
	setNow(t0)
}

func TestHoldReclaim(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag9")
	root := openFor(cur, ag, "account", rules(""), 1000)
	g := getGrant(root)
	t0 := now()
	testing.SetRealm(testing.NewUserRealm(ag))
	id := hid(t, Authorize(cross(cur), root, payee.String(), 100, "pay-rc", t0+100, "order-7"))
	uassert.True(t, strings.Contains(GetHold(id), `"ref":"order-7"`))

	testing.SetRealm(testing.NewUserRealm(other))
	uassert.Equal(t, "bad_state", Reclaim(cross(cur), id))
	setNow(t0 + 99)
	testing.SetRealm(testing.NewUserRealm(other))
	uassert.Equal(t, "bad_state", Reclaim(cross(cur), id))
	setNow(t0 + 100)
	uassert.Equal(t, "expired", capture(cur, payee, id))
	testing.SetRealm(testing.NewUserRealm(other))
	uassert.Equal(t, "ok", Reclaim(cross(cur), id))
	uassert.Equal(t, int64(0), g.Counters().Spent)
	uassert.Equal(t, 0, g.Counters().PeriodCount)
	uassert.Equal(t, int64(0), g.Held)
	uassert.Equal(t, "bad_state", Reclaim(cross(cur), id))
	uassert.Equal(t, "bad_state", capture(cur, payee, id))
	testing.SetRealm(testing.NewUserRealm(payee))
	uassert.Equal(t, "bad_state", Void(cross(cur), id))
	uassert.Equal(t, int64(0), g.Counters().Spent)
	uassert.True(t, strings.Contains(GetHold(id), `"state":"reclaimed"`))
	uassert.True(t, strings.Contains(agents.Stats(ag.String()), `"reclaimed":1`))
	setNow(t0)
}

func TestHoldPaymentIDReuse(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag10")
	ag2 := testutils.TestAddress("h-ag11")
	k := testutils.TestAddress("h-k11")
	root := openFor(cur, ag, "account", rules(";sub_max=500"), 1000)
	root2 := openFor(cur, ag2, "account", rules(""), 1000)
	c := delegate(cur, ag, root, k, "budget=500;payees="+payee.String())
	id := hid(t, auth(cur, ag, root, payee.String(), 100, "pay-dup"))
	uassert.Equal(t, "already_settled", auth(cur, ag, root, payee.String(), 100, "pay-dup"))
	// paymentIDs are scoped per root: a child shares its root's set
	uassert.Equal(t, "already_settled", auth(cur, k, c, payee.String(), 100, "pay-dup"))
	testing.SetRealm(testing.NewUserRealm(payee))
	Void(cross(cur), id)
	uassert.Equal(t, "already_settled", auth(cur, ag, root, payee.String(), 100, "pay-dup"))
	uassert.Equal(t, int64(0), getGrant(root).Held)
	uassert.True(t, strings.Contains(agents.Stats(ag.String()), `"already_settled":2`))
	// another root may use the same paymentID
	id2 := hid(t, auth(cur, ag2, root2, payee.String(), 100, "pay-dup"))
	_, _, _, pid, _, _, _ := HoldInfo(id2)
	uassert.Equal(t, "pay-dup", pid)
	uassert.Equal(t, "ok", capture(cur, payee, id2))
	uassert.Equal(t, "already_settled", auth(cur, ag2, root2, payee.String(), 100, "pay-dup"))
}

func TestHoldWithdrawAndEscrow(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag12")
	root := openFor(cur, ag, "account", rules(""), 1000)
	g := getGrant(root)
	id := hid(t, auth(cur, ag, root, payee.String(), 600, "pay-w"))
	testing.SetRealm(testing.NewUserRealm(owner))
	uassert.AbortsContains(t, cur, "exceeds free funds", func() { Withdraw(cross(cur), root, 401) })
	Withdraw(cross(cur), root, 400)
	uassert.Equal(t, escrow, bal(realmAddr))
	uassert.Equal(t, "ok", capture(cur, payee, id))
	uassert.Equal(t, escrow, bal(realmAddr))
	uassert.Equal(t, int64(600), g.Deposit)
	uassert.Equal(t, int64(600), g.Paid)
	testing.SetRealm(testing.NewUserRealm(owner))
	uassert.AbortsContains(t, cur, "exceeds free funds", func() { Withdraw(cross(cur), root, 1) })
	// budget left but no free funds
	uassert.Equal(t, "budget_exceeded", auth(cur, ag, root, payee.String(), 1, "pay-w2"))
}

func TestHoldRefusalsRecord(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag13")
	root := openFor(cur, ag, "account", rules(";max=500;recurrence=1"), 1000)
	uassert.Equal(t, "payee_not_allowed", auth(cur, ag, root, other.String(), 10, "pay-r1"))
	uassert.Equal(t, "amount_out_of_range", auth(cur, ag, root, payee.String(), 501, "pay-r2"))
	uassert.Equal(t, "amount_out_of_range", auth(cur, ag, root, payee.String(), 0, "pay-r3"))
	hid(t, auth(cur, ag, root, payee.String(), 10, "pay-r4"))
	uassert.Equal(t, "recurrence_exceeded", auth(cur, ag, root, payee.String(), 10, "pay-r5"))
	s := agents.Stats(ag.String())
	uassert.True(t, strings.Contains(s, `"denied":4`), s)
	uassert.True(t, strings.Contains(s, `"payee_not_allowed":1`), s)
	uassert.True(t, strings.Contains(s, `"amount_out_of_range":2`), s)
	uassert.True(t, strings.Contains(s, `"recurrence_exceeded":1`), s)
	// refused paymentIDs stay usable
	uassert.Equal(t, "recurrence_exceeded", auth(cur, ag, root, payee.String(), 10, "pay-r1"))

	root2 := openFor(cur, ag, "account", rules(""), 1000)
	uassert.Equal(t, "budget_exceeded", auth(cur, ag, root2, payee.String(), 1<<62, "pay-big"))
	uassert.Equal(t, "budget_exceeded", auth(cur, ag, root2, payee.String(), 9223372036854775807, "pay-big"))
	setExpires(getGrant(root2), now())
	uassert.Equal(t, "expired", auth(cur, ag, root2, payee.String(), 1, "pay-exp"))
}

func TestHoldUnauthorizedNotRecorded(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag14")
	root := openFor(cur, ag, "account", rules(""), 1000)
	uassert.Equal(t, "unauthorized", auth(cur, other, root, payee.String(), 10, "pay-u"))
	uassert.Equal(t, "unauthorized", auth(cur, owner, root, payee.String(), 10, "pay-u"))
	testing.SetRealm(testing.NewUserRealm(ag))
	withSession(ag, func() {
		uassert.Equal(t, "unauthorized", Authorize(cross(cur), root, payee.String(), 10, "pay-u", now()+60, ""))
	})
	uassert.Equal(t, "not_found", auth(cur, ag, 999999, payee.String(), 10, "pay-u"))
	contains(t, agents.Stats(ag.String()), `"actions":0`)
	contains(t, agents.Stats(other.String()), `"actions":0`)
	// paymentID untouched
	hid(t, auth(cur, ag, root, payee.String(), 10, "pay-u"))
}

func TestHoldSessionAgent(cur realm, t *testing.T) {
	sk := testutils.TestAddress("h-sk")
	root := openFor(cur, sk, "session", rules(""), 1000)
	testing.SetRealm(testing.NewUserRealm(owner))
	withSession(sk, func() {
		r := Authorize(cross(cur), root, payee.String(), 10, "pay-s", now()+60, "")
		hid(t, r)
	})
	uassert.Equal(t, "unauthorized", auth(cur, sk, root, payee.String(), 10, "pay-s2"))
}

func TestHoldBadInput(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag15")
	root := openFor(cur, ag, "account", rules(""), 1000)
	testing.SetRealm(testing.NewUserRealm(ag))
	p := payee.String()
	call := func(to, pid string, dl int64, ref string) func() {
		return func() { Authorize(cross(cur), root, to, 10, pid, dl, ref) }
	}
	ok := now() + 60
	uassert.AbortsContains(t, cur, "paymentID", call(p, "", ok, ""))
	uassert.AbortsContains(t, cur, "paymentID", call(p, strings.Repeat("a", 65), ok, ""))
	uassert.AbortsContains(t, cur, "paymentID", call(p, "a b", ok, ""))
	uassert.AbortsContains(t, cur, "paymentID", call(p, "a\"b", ok, ""))
	uassert.AbortsContains(t, cur, "deadline", call(p, "x", now(), ""))
	uassert.AbortsContains(t, cur, "deadline", call(p, "x", now()+86400+1, ""))
	uassert.AbortsContains(t, cur, "payee", call("nope", "x", ok, ""))
	uassert.AbortsContains(t, cur, "payee", call("gno.land/r/a\"b", "x", ok, ""))
	uassert.AbortsContains(t, cur, "ref", call(p, "x", ok, strings.Repeat("r", 65)))
	uassert.AbortsContains(t, cur, "ref", call(p, "x", ok, "a\\b"))
	// boundary values accepted
	hid(t, Authorize(cross(cur), root, p, 10, strings.Repeat("A", 64), now()+86400, "Az09_.:-"))
	hid(t, Authorize(cross(cur), root, p, 10, "aZ0_.:-", now()+1, ""))
}

func TestHoldInfo(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag-info")
	root := openFor(cur, ag, "account", rules(""), 1000)
	id := hid(t, auth(cur, ag, root, payee.String(), 120, "pay-info"))
	g, p, a, pid, st, dl, ok := HoldInfo(id)
	uassert.True(t, ok)
	uassert.Equal(t, root, g)
	uassert.Equal(t, payee.String(), p)
	uassert.Equal(t, int64(120), a)
	uassert.Equal(t, "pay-info", pid)
	uassert.Equal(t, "held", st)
	uassert.Equal(t, now()+3600, dl)
	_, _, _, _, _, _, ok = HoldInfo("999999/x")
	uassert.False(t, ok)
	uassert.Equal(t, "", HoldRef(id))
	uassert.Equal(t, "", HoldRef("999999/x"))
	testing.SetRealm(testing.NewUserRealm(ag))
	ref := hid(t, Authorize(cross(cur), root, payee.String(), 10, "pay-ref", now()+3600, "abc123"))
	uassert.Equal(t, "abc123", HoldRef(ref))
}

func TestHoldReplayWithinGrace(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag17")
	root := openFor(cur, ag, "account", rules(""), 1000)
	t0 := now()
	id := hid(t, auth(cur, ag, root, payee.String(), 10, "pay-g1"))
	uassert.Equal(t, strconv.FormatUint(root, 10)+"/pay-g1", id)
	uassert.Equal(t, "ok", capture(cur, payee, id))
	setNow(t0 + 3600 + settleGrace - 1)
	uassert.Equal(t, "already_settled", auth(cur, ag, root, payee.String(), 10, "pay-g1"))
	uassert.True(t, strings.Contains(GetHold(id), `"state":"captured"`))
	setNow(t0)
}

func TestHoldGC(cur realm, t *testing.T) {
	ag := testutils.TestAddress("h-ag18")
	ag2 := testutils.TestAddress("h-ag19")
	root := openFor(cur, ag, "account", rules(approvalRules), 1000)
	root2 := openFor(cur, ag2, "account", rules(""), 1000)
	t0 := now()
	var settled []string
	for i := 0; i < 6; i++ {
		id := hid(t, auth(cur, ag, root, payee.String(), 10, "gc-"+strconv.Itoa(i)))
		uassert.Equal(t, "ok", capture(cur, payee, id))
		settled = append(settled, id)
	}
	held := hid(t, auth(cur, ag, root, payee.String(), 10, "gc-held"))
	task := taskOf(t, auth(cur, ag, root, payee.String(), 300, "gc-rej"))
	uassert.Equal(t, "ok", reject(cur, owner, task))
	other2 := hid(t, auth(cur, ag2, root2, payee.String(), 10, "gc-0"))
	uassert.Equal(t, "ok", capture(cur, payee, other2))

	setNow(t0 + 3600 + settleGrace)
	// a refused Authorize still collects: up to gcBatch settled holds of this root
	uassert.Equal(t, "payee_not_allowed", auth(cur, ag, root, other.String(), 10, "gc-x"))
	gone := ""
	n := 0
	for _, id := range settled {
		if getHold(id) == nil {
			n++
			gone = id[strings.IndexByte(id, '/')+1:]
		}
	}
	uassert.Equal(t, gcBatch, n)
	uassert.True(t, getHold(held) != nil)
	uassert.True(t, getHold(other2) != nil)
	// a collected paymentID is reusable; the call also collects the rest
	id := hid(t, auth(cur, ag, root, payee.String(), 10, gone))
	uassert.True(t, strings.Contains(GetHold(id), `"state":"held"`))
	for _, s := range settled {
		if s != id {
			uassert.True(t, getHold(s) == nil, s)
		}
	}
	// held holds are never collected, even long past their deadline
	uassert.True(t, getHold(held) != nil)
	uassert.Equal(t, int64(20), getGrant(root).Held)
	uassert.Equal(t, 2, getGrant(root).OpenHolds)
	// a rejected paymentID stays refused
	uassert.Equal(t, "already_settled", auth(cur, ag, root, payee.String(), 300, "gc-rej"))

	testing.SetRealm(testing.NewUserRealm(other))
	uassert.Equal(t, "ok", Reclaim(cross(cur), held))
	uassert.Equal(t, int64(10), getGrant(root).Held)
	setNow(t0)
}
