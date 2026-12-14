package behalf

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
	"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0"
)

const (
	testMandate  = "6d0f6b3b8c1e2a4f5d7c9e0b1a2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e"
	testVerifier = "2a5a2f65d750863e5afefce8ddfca8f07edd3b92e653f3f01f40742fa4b0b8dd"
)

// Attestations below are ed25519 signatures (bridge/internal/ap2.Attest) by
// the key of bridge/internal/ap2/testdata/attestation-v1.json (pubkey
// testVerifier) over ap2Message on chain "dev" at block time ap2T, mandate
// testMandate, payee shop unless noted.
const (
	ap2T    = 1900000000
	ap2D    = ap2T + 3600
	shop2   = "gno.land/r/test/shop2"
	closed1 = "5ab10563839b416e85cedac2110c0eae32fea0cea67dc0b0bdfe8f43ac74fb82"
	closed2 = "7e206e8ab4dba238f27daed4faaf156743afc1e62564a4dd53e3b539f43b888c"
	closed3 = "7c206ac212ff04eed235b11f5bedc58b686affac085e9aa29652f3651629684b"
	closed4 = "3f0d2bcb78786c295f10dd1ee2e7c0c81b756f17364760c4497b3cd3564cd403"
	// grant 7001
	sigV1 = "7a97040cf96a1afa2db8940deadccb139c365ded4b2495e05a9766a43acb027867fdb76c429f6b07fa9cf70e0f247197033be89abdff75339c65938bbcaf0006" // closed1, 100, ap2-1, ap2D
	sigV2 = "b7b7ff11b4c7a1141f15f5522fe3f82521978f47b3ca42ef3dd5eecff23ec0f98b2b93ff3739894c423c733177fbe81aaa88e19d3769066f1c48ce653b221a0e" // closed2, shop2, 100, ap2-2, ap2D
	sigV3 = "f39b88c72bb9292ee19e121d3c72e0ade94206feda715eaaadce0a0fd1f9584cd74e42b82421b303b6a3ca9ef9b4cdad74e122e59011d7f1110e006f00dec101" // closed3, 100, ap2-3, ap2D
	sigV4 = "99f6c7a3b1e14587e4ae4d8d125c62df9aaf628c58186615ec3d07fd03a0da6849723c17f7472890166fe2b684358c77e67c1e3742f771ac6935a8c0f9c1e209" // closed4, 100, ap2-4, ap2T+7200
	// grant 7002: closed1, 100, ap2-b, ap2D, ref r1
	sigB      = "c41bcc9a3eda0d55c2511bb7c949c224e7cc382b4aca8f0c7a18cbfeadd01e371efb9ccbc0c3b74000276078162372900de71845ff3e075711b9b1c6ac8d7803"
	sigBChain = "5f8ed41efacd6cfed07b0fa3364da9e26314eaa8a2658ddcd75e8c54ac72e596400a51d3f5a340097d8485beabf47e8348930998ac9ef873ecc3b3036e91be0b" // chain "other"
	sigBRealm = "b90e76c889feb285aa7e444e784632dad50baf87a9ab3968526c45ae4d960eeef3c7ac30322f4a8bf5e27e49d282d5baa0e988b72d6b42bb513a1ac999ad6505" // realm gno.land/r/x/behalf/v0
	sigBKey   = "9885b8cef057dc4696cd62ebc95af36bb9644fec49caaa94d2d8f9ccaefc74a260804ae1e6dc7b1049d37f42b9cdfe22b904c61e1231336e85655946988c8209" // another key
	// closed1, 100, ap2D; grant 7004 ap2-s, 7005 ap2-a
	sigS = "e22ce60a4bb36f5638edc19f3509adcf9fdce88809a25eac82550c9df6d2f2c8ec7ebba51705cd9180405f722e2affc9d3b492ea8413afea3ec0b4430883680f"
	sigA = "51f67d3cb5c3886dd07dc2742082be9e9b57ce40f3630a3c315309e0ed8b9b03d49fe534c37b5251764ef95cffe1908505b191dbbb379bd2d3eb83688ba9da03"
	// closed1/closed2, 100, ap2D; grant 7007 ap2-p1/ap2-p2, 7009 ap2-c
	sigP1 = "9ee4e89862d56340b88c7b983438ee0017a46ab5a94d88f7a42654507bed4ce3cb24e1e89606316def6b9e3c9ebc27dfbd39ded1b2a4ffd422e8835508669c01"
	sigP2 = "c72c6f58fd7e8f7494dfc116e37a7aa31403e479ac600a4aabaf770cf124fd5ba8a40210cbbe3540fe4cc7ffd9e5d2f84e1cf5c985f1a595ff97ed3310030f01"
	sigC  = "5e5289e4e6b6fa96a7277897e10534a289ebdf2ad17420a0a84cd40d529bfac6101e22b2f229eec33d4d985ebb5f19de4b1c13cedf85c4d34a2cc62b7b05a10d"
)

// ap2Grant opens and binds grant id at block time ap2T; the attestations
// sign fixed grant ids.
func ap2Grant(cur realm, t *testing.T, id uint64, ag address, keyType, c string) uint64 {
	if lastID >= id {
		t.Fatalf("grant id %d already used", id)
	}
	lastID = id - 1
	setNow(ap2T)
	testing.SetRealm(testing.NewUserRealm(owner))
	fund(cur, 1000)
	gid := OpenGrant(cross(cur), ag, keyType, c, "", 0)
	bindAs(cur, owner, gid, testMandate, testVerifier)
	return gid
}

func ap2(cur realm, as address, gid uint64, to string, amt int64, pid string, dl int64, ref, closed, sig string) string {
	testing.SetRealm(testing.NewUserRealm(as))
	return AuthorizeAP2(cross(cur), gid, to, amt, pid, dl, ref, closed, sig)
}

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

func TestAP2MessageGolden(t *testing.T) {
	// bridge/internal/ap2/testdata/attestation-v1.json
	msg := ap2Message(agents.BehalfPath, 1, "1144b8db0e778ffc97c4d94f0070214c2fcee2223bd215ef015a5df3c8aa12bf",
		"a11f699eba7f998c04c023e714b5cb507f9c4e39e904dc4d71c7d1bdb1232ca4",
		"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0", 100000, "task-1", 1800000000, "in:3f2a")
	uassert.Equal(t, "behalf/ap2/v1\ndev\ngno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0\n1\n"+
		"1144b8db0e778ffc97c4d94f0070214c2fcee2223bd215ef015a5df3c8aa12bf\n"+
		"a11f699eba7f998c04c023e714b5cb507f9c4e39e904dc4d71c7d1bdb1232ca4\n"+
		"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0\n100000\ntask-1\n1800000000\nin:3f2a", msg)
	pub, _ := hex.DecodeString(testVerifier)
	sig, _ := hex.DecodeString("23b1730812dc0aeb1fb740a95e8198d86cd7a3c0efe5d9d8f93730d110baa000c8a593f6dc5de5797a791e979323f7c112b667668aae6341cd6e12732e75800e")
	uassert.True(t, ed25519.Verify(pub, []byte(msg), sig))
}

// One live presentation per mandate: a second presentation, at the same or
// another merchant, is refused while the first hold is held, and allowed once
// it is captured, voided or reclaimed.
func TestAP2LivePresentation(cur realm, t *testing.T) {
	t0 := now()
	defer setNow(t0)
	ag := testutils.TestAddress("ap2-a1")
	gid := ap2Grant(cur, t, 7001, ag, "account", "budget=1000;payees="+shop+","+shop2)

	uassert.Equal(t, "ok:7001/ap2-1", ap2(cur, ag, gid, shop, 100, "ap2-1", ap2D, "", closed1, sigV1))
	g := getGrant(gid)
	uassert.Equal(t, "7001/ap2-1", g.AP2Live)
	uassert.True(t, strings.HasSuffix(GetGrant(gid), `"ap2Live":"7001/ap2-1"}`), GetGrant(gid))
	uassert.Equal(t, int64(100), g.Held)

	uassert.Equal(t, "mandate_in_use", ap2(cur, ag, gid, shop2, 100, "ap2-2", ap2D, "", closed2, sigV2))
	uassert.Equal(t, "mandate_in_use", ap2(cur, ag, gid, shop, 100, "ap2-1", ap2D, "", closed1, sigV1))
	uassert.Equal(t, "{}", GetHold("7001/ap2-2"))
	uassert.Equal(t, int64(100), g.Held)
	uassert.True(t, strings.Contains(agents.Stats(ag.String()), `"mandate_in_use":2`), agents.Stats(ag.String()))
	e := lastLog(gid, 1)[0]
	uassert.Equal(t, "denied mandate_in_use ap2-1", e.Kind+" "+e.Reason+" "+e.PaymentID)

	testing.SetRealm(testing.NewCodeRealm(shop))
	uassert.Equal(t, "ok", Capture(cross(cur), "7001/ap2-1"))
	uassert.Equal(t, "already_settled", ap2(cur, ag, gid, shop, 100, "ap2-1", ap2D, "", closed1, sigV1))
	uassert.Equal(t, "ok:7001/ap2-2", ap2(cur, ag, gid, shop2, 100, "ap2-2", ap2D, "", closed2, sigV2))
	uassert.Equal(t, "7001/ap2-2", g.AP2Live)

	testing.SetRealm(testing.NewCodeRealm(shop2))
	uassert.Equal(t, "ok", Void(cross(cur), "7001/ap2-2"))
	uassert.Equal(t, "ok:7001/ap2-3", ap2(cur, ag, gid, shop, 100, "ap2-3", ap2D, "", closed3, sigV3))

	setNow(ap2D)
	testing.SetRealm(testing.NewUserRealm(other))
	uassert.Equal(t, "ok", Reclaim(cross(cur), "7001/ap2-3"))
	uassert.Equal(t, "ok:7001/ap2-4", ap2(cur, ag, gid, shop, 100, "ap2-4", ap2T+7200, "", closed4, sigV4))
	uassert.Equal(t, "7001/ap2-4", g.AP2Live)
	uassert.Equal(t, int64(200), g.Counters().Spent) // captured 100 + held 100
}

func TestAP2BadAttestation(cur realm, t *testing.T) {
	t0 := now()
	defer setNow(t0)
	ag := testutils.TestAddress("ap2-a2")
	gid := ap2Grant(cur, t, 7002, ag, "account", "budget=1000;payees="+shop+","+shop2)
	type pres struct {
		to               string
		amt              int64
		pid              string
		dl               int64
		ref, closed, sig string
	}
	bad := []pres{
		{shop, 101, "ap2-b", ap2D, "r1", closed1, sigB},
		{shop2, 100, "ap2-b", ap2D, "r1", closed1, sigB},
		{shop, 100, "ap2-x", ap2D, "r1", closed1, sigB},
		{shop, 100, "ap2-b", ap2D - 1, "r1", closed1, sigB},
		{shop, 100, "ap2-b", ap2D, "r2", closed1, sigB},
		{shop, 100, "ap2-b", ap2D, "", closed1, sigB},
		{shop, 100, "ap2-b", ap2D, "r1", closed2, sigB},
		{shop, 100, "ap2-b", ap2D, "r1", closed1, sigBChain},
		{shop, 100, "ap2-b", ap2D, "r1", closed1, sigBRealm},
		{shop, 100, "ap2-b", ap2D, "r1", closed1, sigBKey},
		{shop, 100, "ap2-1", ap2D, "", closed1, sigV1}, // signed for grant 7001
	}
	for _, p := range bad {
		uassert.Equal(t, "unauthorized", ap2(cur, ag, gid, p.to, p.amt, p.pid, p.dl, p.ref, p.closed, p.sig))
	}
	g := getGrant(gid)
	uassert.Equal(t, int64(0), g.Held)
	uassert.Equal(t, "", g.AP2Live)
	uassert.Equal(t, uint64(len(bad)), g.RecentN)
	uassert.True(t, strings.Contains(agents.Stats(ag.String()), `"unauthorized":11`), agents.Stats(ag.String()))

	// Not the grant's agent: refused like Authorize, without a Denied record.
	uassert.Equal(t, "unauthorized", ap2(cur, other, gid, shop, 100, "ap2-b", ap2D, "r1", closed1, sigB))
	uassert.Equal(t, uint64(len(bad)), g.RecentN)

	for _, f := range []func(){
		func() { ap2(cur, ag, gid, shop, 100, "ap2-b", ap2D, "r1", strings.ToUpper(closed1), sigB) },
		func() { ap2(cur, ag, gid, shop, 100, "ap2-b", ap2D, "r1", closed1[:62], sigB) },
	} {
		uassert.AbortsWithMessage(t, cur, "behalf: closedHash must be 64 lowercase hex", f)
	}
	for _, f := range []func(){
		func() { ap2(cur, ag, gid, shop, 100, "ap2-b", ap2D, "r1", closed1, "zz"+sigB[2:]) },
		func() { ap2(cur, ag, gid, shop, 100, "ap2-b", ap2D, "r1", closed1, sigB[:126]) },
		func() { ap2(cur, ag, gid, shop, 100, "ap2-b", ap2D, "r1", closed1, "") },
	} {
		uassert.AbortsWithMessage(t, cur, "behalf: attestation must be 128 hex", f)
	}

	uassert.Equal(t, "ok:7002/ap2-b", ap2(cur, ag, gid, shop, 100, "ap2-b", ap2D, "r1", closed1, sigB))
	uassert.Equal(t, "r1", HoldRef("7002/ap2-b"))
}

func TestAP2Unbound(cur realm, t *testing.T) {
	ag := testutils.TestAddress("ap2-a3")
	gid := openFor(cur, ag, "account", rules(""), 1000)
	uassert.Equal(t, "not_ap2", ap2(cur, ag, gid, payee.String(), 100, "ap2-u", now()+3600, "", closed1, sigV1))
	uassert.Equal(t, uint64(0), getGrant(gid).RecentN)
	uassert.Equal(t, "not_found", ap2(cur, ag, 999999, payee.String(), 100, "ap2-u", now()+3600, "", closed1, sigV1))
	uassert.AbortsWithMessage(t, cur, "behalf: deadline must be within 24 hours", func() {
		ap2(cur, ag, gid, payee.String(), 100, "ap2-u", now(), "", closed1, sigV1)
	})
	uassert.AbortsWithMessage(t, cur, "behalf: invalid paymentID", func() {
		ap2(cur, ag, gid, payee.String(), 100, "a/b", now()+3600, "", closed1, sigV1)
	})
}

func TestAP2SessionAgent(cur realm, t *testing.T) {
	t0 := now()
	defer setNow(t0)
	sk := testutils.TestAddress("ap2-sk")
	gid := ap2Grant(cur, t, 7004, sk, "session", "budget=1000;payees="+shop)
	// The session key signing as itself is not the grant's agent.
	uassert.Equal(t, "unauthorized", ap2(cur, sk, gid, shop, 100, "ap2-s", ap2D, "", closed1, sigS))
	withSession(sk, func() {
		uassert.Equal(t, "ok:7004/ap2-s", ap2(cur, owner, gid, shop, 100, "ap2-s", ap2D, "", closed1, sigS))
	})
	uassert.Equal(t, "7004/ap2-s", getGrant(gid).AP2Live)
}

func TestAP2Approval(cur realm, t *testing.T) {
	t0 := now()
	defer setNow(t0)
	ag := testutils.TestAddress("ap2-a5")
	gid := ap2Grant(cur, t, 7005, ag, "account", "budget=1000;approve_above=50;payees="+shop)
	task := taskOf(t, ap2(cur, ag, gid, shop, 100, "ap2-a", ap2D, "", closed1, sigA))
	uassert.Equal(t, "", getGrant(gid).AP2Live)
	uassert.Equal(t, "ok", approve(cur, owner, task))
	// The approved payment completes only with its attestation.
	uassert.Equal(t, "ap2_required", auth(cur, ag, gid, shop, 100, "ap2-a"))
	uassert.Equal(t, "ok:7005/ap2-a", ap2(cur, ag, gid, shop, 100, "ap2-a", ap2D, "", closed1, sigA))
	uassert.Equal(t, "7005/ap2-a", getGrant(gid).AP2Live)
}

// Approvals do not hold the mandate: two approved presentations still settle
// one at a time.
func TestAP2TwoApprovals(cur realm, t *testing.T) {
	t0 := now()
	defer setNow(t0)
	ag := testutils.TestAddress("ap2-a7")
	gid := ap2Grant(cur, t, 7007, ag, "account", "budget=1000;approve_above=50;payees="+shop)
	t1 := taskOf(t, ap2(cur, ag, gid, shop, 100, "ap2-p1", ap2D, "", closed1, sigP1))
	t2 := taskOf(t, ap2(cur, ag, gid, shop, 100, "ap2-p2", ap2D, "", closed2, sigP2))
	uassert.Equal(t, "ok", approve(cur, owner, t1))
	uassert.Equal(t, "ok", approve(cur, owner, t2))
	uassert.Equal(t, "ok:7007/ap2-p1", ap2(cur, ag, gid, shop, 100, "ap2-p1", ap2D, "", closed1, sigP1))
	uassert.Equal(t, "mandate_in_use", ap2(cur, ag, gid, shop, 100, "ap2-p2", ap2D, "", closed2, sigP2))
	testing.SetRealm(testing.NewCodeRealm(shop))
	uassert.Equal(t, "ok", Capture(cross(cur), "7007/ap2-p1"))
	uassert.Equal(t, "ok:7007/ap2-p2", ap2(cur, ag, gid, shop, 100, "ap2-p2", ap2D, "", closed2, sigP2))
}

// A bound child of an unbound root shares the root's counters with the root's
// plain Authorize payments.
func TestAP2SharedCounters(cur realm, t *testing.T) {
	t0 := now()
	defer setNow(t0)
	if lastID >= 7008 {
		t.Fatalf("grant id 7008 already used")
	}
	lastID = 7007
	setNow(ap2T)
	ag := testutils.TestAddress("ap2-a6")
	k := testutils.TestAddress("ap2-k6")
	root := openFor(cur, ag, "account", "budget=300;sub_max=300;payees="+shop, 1000)
	gid := delegate(cur, ag, root, k, "budget=300;payees="+shop)
	uassert.Equal(t, uint64(7009), gid)
	bindAs(cur, owner, gid, testMandate, testVerifier)
	uassert.Equal(t, "ok:7008/plain-1", auth(cur, ag, root, shop, 250, "plain-1"))
	uassert.Equal(t, "exceeds_parent", ap2(cur, k, gid, shop, 100, "ap2-c", ap2D, "", closed1, sigC))
	uassert.Equal(t, "", getGrant(gid).AP2Live)
	testing.SetRealm(testing.NewCodeRealm(shop))
	uassert.Equal(t, "ok", Void(cross(cur), "7008/plain-1"))
	uassert.Equal(t, "ok:7008/ap2-c", ap2(cur, k, gid, shop, 100, "ap2-c", ap2D, "", closed1, sigC))
	uassert.Equal(t, int64(100), getGrant(root).Counters().Spent)
}

// Binding a grant closes Authorize and Charge on it and its descendants;
// AuthorizeAP2 needs the leaf itself bound.
func TestAP2RequiredBelowBinding(cur realm, t *testing.T) {
	ag := testutils.TestAddress("ap2-a8")
	k := testutils.TestAddress("ap2-k8")
	root := openFor(cur, ag, "account", "budget=1000;sub_max=500;payees="+shop+";charge="+shop, 1000)
	c := delegate(cur, ag, root, k, "budget=500;payees="+shop+";charge="+shop)
	uassert.Equal(t, "ok:"+u64(root)+"/before", auth(cur, ag, root, shop, 10, "before"))
	bindAs(cur, owner, root, testMandate, testVerifier)
	n := getGrant(root).RecentN
	uassert.Equal(t, "ap2_required", auth(cur, ag, root, shop, 10, "after"))
	uassert.Equal(t, "ap2_required", auth(cur, k, c, shop, 10, "child"))
	uassert.Equal(t, "ap2_required", charge(cur, shop, ag, root, 10))
	uassert.Equal(t, "ap2_required", charge(cur, shop, k, c, 10))
	uassert.Equal(t, "not_ap2", ap2(cur, k, c, shop, 10, "child", now()+3600, "", closed1, sigV1))
	uassert.Equal(t, n, getGrant(root).RecentN)
	uassert.Equal(t, uint64(0), getGrant(c).RecentN)
	// Still the grant's agent check first.
	uassert.Equal(t, "unauthorized", auth(cur, other, root, shop, 10, "x"))
}
