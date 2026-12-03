package behalf

import (
	"strings"
	"testing"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
)

const (
	testMandate  = "6d0f6b3b8c1e2a4f5d7c9e0b1a2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e"
	testVerifier = "ea4a6c63e29c520abef5507b132ec5f9954776aebebe7b92421eea691446d22c"
)

func bindAs(cur realm, as address, gid uint64, mandate, key string) {
	testing.SetRealm(testing.NewUserRealm(as))
	BindAP2(cross(cur), gid, mandate, key)
}

func TestBindAP2Owner(cur realm, t *testing.T) {
	ag := testutils.TestAddress("ap2-b1")
	gid := openFor(cur, ag, "account", rules(""), 1000)
	uassert.True(t, strings.HasSuffix(GetGrant(gid), `,"ap2Mandate":"","ap2Verifier":"","ap2Live":""}`), GetGrant(gid))
	uassert.False(t, strings.Contains(Render("grant/"+u64(gid)), "AP2"))

	bindAs(cur, owner, gid, testMandate, testVerifier)
	g := getGrant(gid)
	uassert.Equal(t, testMandate, g.AP2Mandate)
	uassert.Equal(t, testVerifier, g.AP2Verifier)
	uassert.True(t, strings.Contains(GetGrant(gid), `"ap2Mandate":"`+testMandate+`","ap2Verifier":"`+testVerifier+`","ap2Live":""}`), GetGrant(gid))
	contains(t, Render("grant/"+u64(gid)), "- AP2 mandate bound: `"+testMandate+"` (verifier `"+testVerifier+"`)\n")

	uassert.AbortsWithMessage(t, cur, "behalf: AP2 mandate already bound", func() {
		bindAs(cur, owner, gid, testVerifier, testMandate)
	})
	uassert.Equal(t, testMandate, getGrant(gid).AP2Mandate)
}

func TestBindAP2Unauthorized(cur realm, t *testing.T) {
	ag := testutils.TestAddress("ap2-b2")
	appr := testutils.TestAddress("ap2-appr")
	testing.SetRealm(testing.NewUserRealm(owner))
	fund(cur, 1000)
	gid := OpenGrant(cross(cur), ag, "session", rules(""), appr, 0)
	for _, who := range []address{ag, appr, other} {
		uassert.AbortsWithMessage(t, cur, "behalf: unauthorized", func() {
			bindAs(cur, who, gid, testMandate, testVerifier)
		})
	}
	// The owner's own session key, signing for the owner.
	withSession(ag, func() {
		uassert.AbortsWithMessage(t, cur, "behalf: unauthorized", func() {
			bindAs(cur, owner, gid, testMandate, testVerifier)
		})
	})
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/test/proxy"))
	uassert.AbortsWithMessage(t, cur, "behalf: unauthorized", func() {
		BindAP2(cross(cur), gid, testMandate, testVerifier)
	})
	uassert.AbortsWithMessage(t, cur, "behalf: grant not found", func() {
		bindAs(cur, owner, 999999, testMandate, testVerifier)
	})
	uassert.Equal(t, "", getGrant(gid).AP2Mandate)
}

func TestBindAP2BadInput(cur realm, t *testing.T) {
	ag := testutils.TestAddress("ap2-b3")
	gid := openFor(cur, ag, "account", rules(""), 1000)
	for _, bad := range []string{"", testMandate[:62], testMandate + "00", strings.ToUpper(testMandate), "g" + testMandate[1:]} {
		uassert.AbortsWithMessage(t, cur, "behalf: mandateHash must be 64 lowercase hex", func() {
			bindAs(cur, owner, gid, bad, testVerifier)
		})
		uassert.AbortsWithMessage(t, cur, "behalf: verifierKey must be 64 lowercase hex", func() {
			bindAs(cur, owner, gid, testMandate, bad)
		})
	}
	uassert.Equal(t, "", getGrant(gid).AP2Mandate)
}

func TestBindAP2Inactive(cur realm, t *testing.T) {
	ag := testutils.TestAddress("ap2-b4")
	gid := openFor(cur, ag, "account", rules(";sub_max=500"), 1000)
	k := testutils.TestAddress("ap2-b4k")
	c := delegate(cur, ag, gid, k, "budget=500;payees="+payee.String())
	testing.SetRealm(testing.NewUserRealm(owner))
	RevokeGrant(cross(cur), gid)
	uassert.AbortsWithMessage(t, cur, "behalf: grant not active", func() {
		bindAs(cur, owner, c, testMandate, testVerifier)
	})

	t0 := now()
	gid2 := openFor(cur, ag, "account", rules(";expires="+u64(uint64(t0+100))), 1000)
	setNow(t0 + 100)
	uassert.AbortsWithMessage(t, cur, "behalf: grant not active", func() {
		bindAs(cur, owner, gid2, testMandate, testVerifier)
	})
	setNow(t0)
}
