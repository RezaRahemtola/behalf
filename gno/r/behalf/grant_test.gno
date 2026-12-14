package behalf

import (
	"chain"
	"chain/banker"
	"strconv"
	"strings"
	"testing"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
	"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0"
)

var (
	owner = testutils.TestAddress("owner")
	agent = testutils.TestAddress("agent")
	kid   = testutils.TestAddress("kid")
	kid2  = testutils.TestAddress("kid2")
	other = testutils.TestAddress("other")
	payee = testutils.TestAddress("payee")
)

func rules(extra string) string {
	return "budget=1000;payees=" + payee.String() + extra
}

func bal(a address) int64 { return banker.NewReadonlyBanker().GetCoin(a, "ugnot") }

// realmAddr is fixed because cur.Address() follows testing.SetRealm.
var realmAddr = chain.PackageAddress("gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0")

// Test balances do not persist across tests but package state does, so escrow is
// re-synced to the bank before each deposit.
func fund(cur realm, amt int64) {
	escrow = bal(realmAddr)
	testing.SetOriginSend(chain.Coins{{"ugnot", amt}})
	testing.IssueCoins(realmAddr, chain.Coins{{"ugnot", amt}})
}

func openAs(cur realm, who address, keyType, c string, deposit int64) uint64 {
	testing.SetRealm(testing.NewUserRealm(who))
	fund(cur, deposit)
	return OpenGrant(cross(cur), agent, keyType, c, "", 0)
}

func withSession(pk address, f func()) {
	old := sessionInfo
	sessionInfo = func() (address, int64, []string, bool) { return pk, 0, nil, true }
	defer func() { sessionInfo = old }()
	f()
}

func TestOpenHappy(cur realm, t *testing.T) {
	id := openAs(cur, owner, "account", rules(";sub_max=500"), 1500)
	g := getGrant(id)
	uassert.Equal(t, owner, g.Owner)
	uassert.Equal(t, owner, g.Approver)
	uassert.Equal(t, id, g.Root)
	uassert.Equal(t, uint64(0), g.Parent)
	uassert.Equal(t, int64(1500), g.Deposit)
	uassert.True(t, strings.Contains(GetGrant(id), `"deposit":1500`))
	uassert.Equal(t, "{}", GetGrant(999999))
}

func TestOpenExpires(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(owner))
	fund(cur, 1000)
	id := OpenGrant(cross(cur), agent, "account", rules(""), other, 1234567890+100)
	g := getGrant(id)
	uassert.Equal(t, int64(1234567990), g.Rules().Expires)
	uassert.Equal(t, other, g.Approver)
	fund(cur, 1000)
	uassert.AbortsContains(t, cur, "expires must be in the future", func() {
		OpenGrant(cross(cur), agent, "account", rules(""), "", 1234567890)
	})
}

func TestOpenInsufficientDeposit(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(owner))
	fund(cur, 999)
	uassert.AbortsContains(t, cur, "deposit below budget", func() {
		OpenGrant(cross(cur), agent, "account", rules(""), "", 0)
	})
}

func TestOpenBadInput(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(owner))
	fund(cur, 1000)
	uassert.AbortsContains(t, cur, "keyType", func() { OpenGrant(cross(cur), agent, "x", rules(""), "", 0) })
	uassert.AbortsContains(t, cur, "invalid agent", func() { OpenGrant(cross(cur), "", "account", rules(""), "", 0) })
	uassert.AbortsContains(t, cur, "behalf: ", func() { OpenGrant(cross(cur), agent, "account", "budget=0", "", 0) })
	testing.SetOriginSend(chain.Coins{{"other", 1000}})
	uassert.AbortsContains(t, cur, "only ugnot", func() { OpenGrant(cross(cur), agent, "account", rules(""), "", 0) })
}

func TestOpenRealmBalanceGuard(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(owner))
	testing.SetOriginSend(chain.Coins{{"ugnot", 5000000}}) // not issued
	uassert.AbortsContains(t, cur, "realm balance below", func() {
		OpenGrant(cross(cur), agent, "account", rules(""), "", 0)
	})
}

func TestOpenSessionPanics(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(owner))
	fund(cur, 1000)
	withSession(agent, func() {
		uassert.AbortsContains(t, cur, "must be called directly by the owner", func() {
			OpenGrant(cross(cur), agent, "account", rules(""), "", 0)
		})
	})
}

func TestOpenNonUserCallPanics(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/someone/proxy"))
	fund(cur, 1000)
	uassert.AbortsContains(t, cur, "must be called directly by the owner", func() {
		OpenGrant(cross(cur), agent, "account", rules(""), "", 0)
	})
}

func TestDelegate(cur realm, t *testing.T) {
	root := openAs(cur, owner, "account", rules(";sub_max=500;max=200"), 1000)

	narrowFail := func(c, msg string) {
		testing.SetRealm(testing.NewUserRealm(agent))
		uassert.AbortsContains(t, cur, msg, func() { DelegateGrant(cross(cur), root, kid, "account", c) })
	}
	narrowFail("budget=600;max=100;payees="+payee.String(), "budget exceeds parent sub_max")
	narrowFail("budget=100;max=100;payees="+other.String(), "payee not allowed")
	narrowFail("budget=100;payees="+payee.String(), "max exceeds parent max")
	narrowFail("budget=100;max=300;payees="+payee.String(), "max exceeds parent max")

	// agent delegates
	testing.SetRealm(testing.NewUserRealm(agent))
	c1 := DelegateGrant(cross(cur), root, kid, "account", "budget=400;max=100;sub_max=100;payees="+payee.String())
	g := getGrant(c1)
	uassert.Equal(t, owner, g.Owner)
	uassert.Equal(t, root, g.Parent)
	uassert.Equal(t, root, g.Root)
	uassert.Equal(t, "account", g.KeyType)
	uassert.Equal(t, int64(0), g.Deposit)
	uassert.Equal(t, 1, len(getGrant(root).Children))

	// owner delegates
	testing.SetRealm(testing.NewUserRealm(owner))
	c2 := DelegateGrant(cross(cur), root, kid2, "account", "budget=100;max=50;payees="+payee.String())
	uassert.Equal(t, 2, len(getGrant(root).Children))
	uassert.Equal(t, root, getGrant(c2).Root)

	// grandchild by the child's agent
	testing.SetRealm(testing.NewUserRealm(kid))
	gc := DelegateGrant(cross(cur), c1, other, "account", "budget=50;max=50;payees="+payee.String())
	uassert.Equal(t, root, getGrant(gc).Root)
	uassert.Equal(t, c1, getGrant(gc).Parent)

	// stranger
	testing.SetRealm(testing.NewUserRealm(other))
	uassert.AbortsContains(t, cur, "unauthorized", func() {
		DelegateGrant(cross(cur), root, other, "account", "budget=10;max=10;payees="+payee.String())
	})
	// sibling's agent is a stranger to c1
	testing.SetRealm(testing.NewUserRealm(kid2))
	uassert.AbortsContains(t, cur, "unauthorized", func() {
		DelegateGrant(cross(cur), c1, other, "account", "budget=10;max=10;payees="+payee.String())
	})
}

func TestDelegateInheritsExpiry(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(owner))
	fund(cur, 1000)
	root := OpenGrant(cross(cur), agent, "account", rules(";sub_max=500"), "", 1234567890+100)
	testing.SetRealm(testing.NewUserRealm(agent))
	c := DelegateGrant(cross(cur), root, kid, "account", "budget=10;payees="+payee.String())
	uassert.Equal(t, int64(1234567990), getGrant(c).Rules().Expires)
}

func TestDelegateNotAllowed(cur realm, t *testing.T) {
	root := openAs(cur, owner, "account", rules(""), 1000)
	testing.SetRealm(testing.NewUserRealm(agent))
	uassert.AbortsContains(t, cur, "delegation not allowed", func() {
		DelegateGrant(cross(cur), root, kid, "account", "budget=10;payees="+payee.String())
	})
	uassert.AbortsContains(t, cur, "not found", func() {
		DelegateGrant(cross(cur), 424242, kid, "account", "budget=10;payees="+payee.String())
	})
}

func TestDelegateSessionAgent(cur realm, t *testing.T) {
	sk := testutils.TestAddress("sessionkey")
	root := openAs(cur, owner, "session", rules(";sub_max=500"), 1000)
	getGrant(root).Agent = sk
	c := "budget=10;payees=" + payee.String()
	// session key signing for the owner
	testing.SetRealm(testing.NewUserRealm(owner))
	withSession(sk, func() { DelegateGrant(cross(cur), root, kid, "account", c) })
	// session key (wrong key) and owner-as-session are refused
	withSession(other, func() {
		uassert.AbortsContains(t, cur, "unauthorized", func() { DelegateGrant(cross(cur), root, kid, "account", c) })
	})
	// account-type agent address used via a session is refused
	root2 := openAs(cur, owner, "account", rules(";sub_max=500"), 1000)
	testing.SetRealm(testing.NewUserRealm(agent))
	withSession(agent, func() {
		uassert.AbortsContains(t, cur, "unauthorized", func() { DelegateGrant(cross(cur), root2, kid, "account", c) })
	})
}

func TestDelegateToSessionKey(cur realm, t *testing.T) {
	sk := testutils.TestAddress("child-sk")
	root := openAs(cur, owner, "account", rules(";sub_max=500"), 1000)
	c := "budget=100;sub_max=10;payees=" + payee.String()
	testing.SetRealm(testing.NewUserRealm(owner))
	uassert.AbortsContains(t, cur, "keyType must be session or account", func() { DelegateGrant(cross(cur), root, sk, "", c) })
	uassert.AbortsContains(t, cur, "keyType must be session or account", func() { DelegateGrant(cross(cur), root, sk, "Session", c) })
	child := DelegateGrant(cross(cur), root, sk, "session", c)
	uassert.Equal(t, "session", getGrant(child).KeyType)
	contains(t, GetGrant(child), `"keyType":"session"`)

	// the child's session key, signing for the root owner, authorizes
	testing.SetRealm(testing.NewUserRealm(owner))
	withSession(sk, func() { hid(t, Authorize(cross(cur), child, payee.String(), 10, "dsk-1", now()+60, "")) })
	uassert.Equal(t, int64(10), getGrant(child).Counters().Spent)
	// the key signing directly, or for another account, is refused
	uassert.Equal(t, "unauthorized", auth(cur, sk, child, payee.String(), 10, "dsk-2"))
	testing.SetRealm(testing.NewUserRealm(other))
	withSession(sk, func() {
		uassert.Equal(t, "unauthorized", Authorize(cross(cur), child, payee.String(), 10, "dsk-3", now()+60, ""))
	})
	// and delegates further only as that session
	testing.SetRealm(testing.NewUserRealm(owner))
	withSession(sk, func() { DelegateGrant(cross(cur), child, kid, "account", "budget=10;payees="+payee.String()) })
}

func TestDelegateRevokedParent(cur realm, t *testing.T) {
	root := openAs(cur, owner, "account", rules(";sub_max=500"), 1000)
	testing.SetRealm(testing.NewUserRealm(owner))
	RevokeGrant(cross(cur), root)
	testing.SetRealm(testing.NewUserRealm(agent))
	uassert.AbortsContains(t, cur, "parent revoked", func() {
		DelegateGrant(cross(cur), root, kid, "account", "budget=10;payees="+payee.String())
	})
}

func TestDelegateExpiredParent(cur realm, t *testing.T) {
	root := openAs(cur, owner, "account", rules(";sub_max=500"), 1000)
	setExpires(getGrant(root), 1234567890)
	testing.SetRealm(testing.NewUserRealm(agent))
	uassert.AbortsContains(t, cur, "parent expired", func() {
		DelegateGrant(cross(cur), root, kid, "account", "budget=10;payees="+payee.String())
	})
}

func TestRevokeCascade(cur realm, t *testing.T) {
	root := openAs(cur, owner, "account", rules(";sub_max=500"), 1000)
	c := "budget=100;sub_max=50;payees=" + payee.String()
	testing.SetRealm(testing.NewUserRealm(agent))
	l1 := DelegateGrant(cross(cur), root, kid, "account", c)
	testing.SetRealm(testing.NewUserRealm(kid))
	l2 := DelegateGrant(cross(cur), l1, kid2, "account", "budget=40;sub_max=10;payees="+payee.String())
	testing.SetRealm(testing.NewUserRealm(kid2))
	l3 := DelegateGrant(cross(cur), l2, other, "account", "budget=5;payees="+payee.String())
	testing.SetRealm(testing.NewUserRealm(agent))
	l1b := DelegateGrant(cross(cur), root, other, "account", c)

	// stranger and a non-parent ancestor's agent cannot revoke
	testing.SetRealm(testing.NewUserRealm(other))
	uassert.AbortsContains(t, cur, "unauthorized", func() { RevokeGrant(cross(cur), l1) })
	testing.SetRealm(testing.NewUserRealm(kid))
	uassert.AbortsContains(t, cur, "unauthorized", func() { RevokeGrant(cross(cur), l3) })
	// root agent cannot revoke the root itself
	testing.SetRealm(testing.NewUserRealm(agent))
	uassert.AbortsContains(t, cur, "unauthorized", func() { RevokeGrant(cross(cur), root) })

	// parent agent revokes subtree
	testing.SetRealm(testing.NewUserRealm(kid))
	RevokeGrant(cross(cur), l2)
	uassert.False(t, effectivelyRevoked(getGrant(l1)))
	uassert.True(t, getGrant(l2).Revoked)
	uassert.False(t, getGrant(l3).Revoked) // only the target is marked
	uassert.True(t, effectivelyRevoked(getGrant(l3)))
	uassert.True(t, strings.Contains(GetGrant(l3), `"revoked":true`))

	// grandchild cannot delegate under a revoked ancestor
	testing.SetRealm(testing.NewUserRealm(other))
	uassert.AbortsContains(t, cur, "parent revoked", func() {
		DelegateGrant(cross(cur), l3, kid, "account", "budget=1;payees="+payee.String())
	})

	// owner revokes whole tree
	testing.SetRealm(testing.NewUserRealm(owner))
	RevokeGrant(cross(cur), root)
	uassert.False(t, getGrant(l1).Revoked)
	for _, id := range []uint64{root, l1, l1b, l2, l3} {
		uassert.True(t, effectivelyRevoked(getGrant(id)))
	}
	testing.SetRealm(testing.NewUserRealm(agent))
	uassert.AbortsContains(t, cur, "parent revoked", func() {
		DelegateGrant(cross(cur), l1, kid, "account", "budget=1;payees="+payee.String())
	})
}

func TestRevokeSessionOwnerPanics(cur realm, t *testing.T) {
	root := openAs(cur, owner, "account", rules(""), 1000)
	testing.SetRealm(testing.NewUserRealm(owner))
	withSession(agent, func() {
		uassert.AbortsContains(t, cur, "unauthorized", func() { RevokeGrant(cross(cur), root) })
	})
}

func TestWithdraw(cur realm, t *testing.T) {
	root := openAs(cur, owner, "account", rules(";sub_max=500"), 1500)
	before := bal(owner)
	g := getGrant(root)
	g.Paid = 300
	g.Held = 200
	g.Spent = 900 // budget usage does not lock funds

	testing.SetRealm(testing.NewUserRealm(owner))
	Withdraw(cross(cur), root, 1000)
	uassert.Equal(t, before+1000, bal(owner))
	uassert.Equal(t, int64(500), g.Deposit)

	uassert.AbortsContains(t, cur, "exceeds free funds", func() { Withdraw(cross(cur), root, 1) })
	uassert.AbortsContains(t, cur, "positive", func() { Withdraw(cross(cur), root, 0) })
	uassert.AbortsContains(t, cur, "positive", func() { Withdraw(cross(cur), root, -5) })

	testing.SetRealm(testing.NewUserRealm(other))
	uassert.AbortsContains(t, cur, "unauthorized", func() { Withdraw(cross(cur), root, 1) })
	testing.SetRealm(testing.NewUserRealm(agent))
	uassert.AbortsContains(t, cur, "unauthorized", func() { Withdraw(cross(cur), root, 1) })

	testing.SetRealm(testing.NewUserRealm(owner))
	withSession(agent, func() {
		uassert.AbortsContains(t, cur, "unauthorized", func() { Withdraw(cross(cur), root, 1) })
	})
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/someone/proxy"))
	uassert.AbortsContains(t, cur, "unauthorized", func() { Withdraw(cross(cur), root, 1) })
}

func TestWithdrawChildPanics(cur realm, t *testing.T) {
	root := openAs(cur, owner, "account", rules(";sub_max=500"), 1000)
	testing.SetRealm(testing.NewUserRealm(agent))
	c := DelegateGrant(cross(cur), root, kid, "account", "budget=10;payees="+payee.String())
	testing.SetRealm(testing.NewUserRealm(owner))
	uassert.AbortsContains(t, cur, "only root grants", func() { Withdraw(cross(cur), c, 1) })
}

func TestDelegateCaps(cur realm, t *testing.T) {
	root := openAs(cur, owner, "account", rules(";sub_max=500"), 1000)
	c := "budget=10;sub_max=10;payees=" + payee.String()
	testing.SetRealm(testing.NewUserRealm(agent))
	for i := 0; i < maxChildren; i++ {
		DelegateGrant(cross(cur), root, testutils.TestAddress("k"+strconv.Itoa(i)), "account", c)
	}
	uassert.AbortsContains(t, cur, "too many children", func() {
		DelegateGrant(cross(cur), root, kid, "account", c)
	})

	// depth: root(0) -> 1 -> 2 -> 3 -> 4; grant at depth 4 cannot delegate
	root2 := openAs(cur, owner, "account", rules(";sub_max=500"), 1000)
	prev, who := root2, agent
	for i := 1; i <= 4; i++ {
		next := testutils.TestAddress("d" + strconv.Itoa(i))
		testing.SetRealm(testing.NewUserRealm(who))
		prev = DelegateGrant(cross(cur), prev, next, "account", c)
		who = next
	}
	testing.SetRealm(testing.NewUserRealm(who))
	uassert.AbortsContains(t, cur, "delegation too deep", func() {
		DelegateGrant(cross(cur), prev, kid, "account", c)
	})
}

func TestDelegateRejectsSelfAndOwner(cur realm, t *testing.T) {
	root := openAs(cur, owner, "account", rules(";sub_max=500"), 1000)
	c := "budget=10;payees=" + payee.String()
	testing.SetRealm(testing.NewUserRealm(agent))
	uassert.AbortsContains(t, cur, "invalid child agent", func() { DelegateGrant(cross(cur), root, agent, "account", c) })
	uassert.AbortsContains(t, cur, "invalid child agent", func() { DelegateGrant(cross(cur), root, owner, "account", c) })
}

func TestOpenConstraintExpiresPast(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(owner))
	fund(cur, 1000)
	uassert.AbortsContains(t, cur, "constraints expires", func() {
		OpenGrant(cross(cur), agent, "account", rules(";expires=1234567890"), "", 0)
	})
}

func TestGrantCreatesAgentEntry(cur realm, t *testing.T) {
	ag := testutils.TestAddress("a-ag-granted")
	child := testutils.TestAddress("a-child-granted")
	uassert.Equal(t, "{}", agents.Stats(ag.String()))
	root := openFor(cur, ag, "account", rules(";sub_max=500"), 1000)
	st := agents.Stats(ag.String())
	contains(t, st, `"actions":0`, `"captured":0`, `"delegated":0`)
	uassert.Equal(t, "{}", agents.Stats(child.String()))
	delegate(cur, ag, root, child, "budget=100;max=100;payees="+payee.String())
	contains(t, agents.Stats(child.String()), `"actions":0`)
	contains(t, agents.Stats(ag.String()), `"actions":1`, `"delegated":1`)
}

func setExpires(g *Grant, ts int64) {
	r := g.Rules()
	r.Expires = ts
	g.setRules(r)
}
