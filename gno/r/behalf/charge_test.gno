package behalf

import (
	"chain"
	"strings"
	"testing"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
)

// charge calls Charge from realm path in a tx signed by signer.
func charge(cur realm, path string, signer address, gid uint64, amt int64) string {
	testing.SetOriginCaller(signer)
	testing.SetRealm(testing.NewCodeRealm(path))
	return Charge(cross(cur), gid, amt, "order-1")
}

func TestChargeUserCaller(cur realm, t *testing.T) {
	ag := testutils.TestAddress("c-ag1")
	root := openFor(cur, ag, "account", "budget=1000;payees="+shop+";charge="+shop, 1000)
	testing.SetOriginCaller(ag)
	testing.SetRealm(testing.NewUserRealm(ag))
	uassert.Equal(t, "unauthorized", Charge(cross(cur), root, 100, ""))
	uassert.Equal(t, int64(0), spent(root))
}

func TestChargeNeedsAgentSignature(cur realm, t *testing.T) {
	ag := testutils.TestAddress("c-ag2")
	root := openFor(cur, ag, "account", "budget=1000;payees="+shop+";charge="+shop, 1000)
	for _, who := range []address{owner, other, payee} {
		uassert.Equal(t, "unauthorized", charge(cur, shop, who, root, 100))
	}
	// an account agent signing through a session key is not the agent
	withSession(ag, func() {
		uassert.Equal(t, "unauthorized", charge(cur, shop, ag, root, 100))
	})
	uassert.Equal(t, "not_found", charge(cur, shop, ag, 999999, 100))
	uassert.Equal(t, int64(0), spent(root))
}

func TestChargeHappyPath(cur realm, t *testing.T) {
	ag := testutils.TestAddress("c-ag3")
	root := openFor(cur, ag, "account", "budget=1000;max=500;approve_above=400;payees="+shop+",gno.land/r/test/listed;charge="+shop, 1000)
	dest := chain.PackageAddress(shop)
	before := bal(dest)
	r := charge(cur, shop, ag, root, 250)
	id := hid(t, r)
	uassert.Equal(t, before+250, bal(dest))
	h := GetHold(id)
	uassert.True(t, strings.Contains(h, `"state":"captured"`), h)
	uassert.True(t, strings.Contains(h, `"paymentId":"charge-`), h)
	uassert.True(t, strings.Contains(h, `"ref":"order-1"`), h)
	g := getGrant(root)
	uassert.Equal(t, int64(250), g.Paid)
	uassert.Equal(t, int64(0), g.Held)

	// pull is opt-in per realm: a listed payee outside charge cannot Charge
	uassert.Equal(t, "unauthorized", charge(cur, "gno.land/r/test/listed", ag, root, 10))
	uassert.Equal(t, "unauthorized", charge(cur, "gno.land/r/test/other", ag, root, 10))
	e := lastLog(root, 1)[0]
	uassert.Equal(t, "denied", e.Kind)
	uassert.Equal(t, "unauthorized", e.Reason)
	uassert.Equal(t, "gno.land/r/test/other", e.Payee)
	uassert.Equal(t, "amount_out_of_range", charge(cur, shop, ag, root, 501))

	// above approve_above: approval, then agent Authorize + realm Capture
	task := taskOf(t, charge(cur, shop, ag, root, 450))
	tk, _ := tasks.Get(task)
	uassert.Equal(t, "ok", approve(cur, owner, task))
	hid2 := hid(t, auth(cur, ag, root, shop, 450, tk.PaymentID))
	testing.SetRealm(testing.NewCodeRealm(shop))
	uassert.Equal(t, "ok", Capture(cross(cur), hid2))
	uassert.Equal(t, before+700, bal(dest))
}

func TestChargeNotOptedIn(cur realm, t *testing.T) {
	ag := testutils.TestAddress("c-ag4")
	root := openFor(cur, ag, "account", "budget=1000;payees="+shop, 1000)
	uassert.Equal(t, "unauthorized", charge(cur, shop, ag, root, 100))
	uassert.Equal(t, int64(0), spent(root))
	// Authorize + Capture still works for the same payee
	id := hid(t, auth(cur, ag, root, shop, 100, "c-pull"))
	testing.SetRealm(testing.NewCodeRealm(shop))
	uassert.Equal(t, "ok", Capture(cross(cur), id))
}

func TestChargeChildList(cur realm, t *testing.T) {
	ag := testutils.TestAddress("c-ag5")
	k := testutils.TestAddress("c-k5")
	root := openFor(cur, ag, "account", "budget=1000;sub_max=500;payees="+shop+",gno.land/r/test/cafe;charge="+shop, 1000)
	testing.SetRealm(testing.NewUserRealm(ag))
	uassert.AbortsContains(t, cur, "charge payee not allowed by parent", func() {
		DelegateGrant(cross(cur), root, k, "budget=100;payees=gno.land/r/test/cafe;charge=gno.land/r/test/cafe")
	})
	c := delegate(cur, ag, root, k, "budget=100;payees="+shop+";charge="+shop)
	hid(t, charge(cur, shop, k, c, 50))
	uassert.Equal(t, int64(50), getGrant(root).Paid)
}

func TestChargeSessionGrant(cur realm, t *testing.T) {
	sk := testutils.TestAddress("c-sk")
	root := openFor(cur, sk, "session", "budget=1000;payees="+shop+";charge="+shop, 1000)
	uassert.Equal(t, "unauthorized", charge(cur, shop, owner, root, 100))
	withSession(sk, func() {
		uassert.Equal(t, "unauthorized", charge(cur, shop, other, root, 100))
		hid(t, charge(cur, shop, owner, root, 100))
	})
	withSession(other, func() {
		uassert.Equal(t, "unauthorized", charge(cur, shop, owner, root, 100))
	})
}
