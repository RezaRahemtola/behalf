package behalf

import (
	"strings"
	"testing"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
	gnotif "gno.land/r/nym-gfanton001/gnotif/v1"
)

const behalfPath = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"

func enableAs(cur realm, who address) string {
	testing.SetOriginCaller(who)
	testing.SetRealm(testing.NewUserRealm(who))
	return EnableNotifications(cross(cur))
}

// One test: the handle and triggers are package state shared by every step.
func TestEnableNotifications(cur realm, t *testing.T) {
	// gno test runs init with an empty OriginCaller.
	deployer = testutils.TestAddress("n-deployer")
	const refused = "only the deployer"

	uassert.AbortsContains(t, cur, refused, func() { enableAs(cur, testutils.TestAddress("n-other")) })
	testing.SetOriginCaller(deployer)
	testing.SetRealm(testing.NewUserRealm(deployer))
	withSession(testutils.TestAddress("n-sess"), func() {
		uassert.AbortsContains(t, cur, refused, func() { EnableNotifications(cross(cur)) })
	})
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/test/relay"))
	uassert.AbortsContains(t, cur, refused, func() { EnableNotifications(cross(cur)) })
	uassert.True(t, notif == nil)
	uassert.Equal(t, "", gnotif.Active(behalfPath))

	ids := enableAs(cur, deployer)
	o, a, ok := strings.Cut(ids, ",")
	uassert.True(t, ok && strings.HasPrefix(o, "v1-") && strings.HasPrefix(a, "v1-") && o != a, ids)
	uassert.Equal(t, ids, gnotif.Active(behalfPath))

	uassert.Equal(t, ids, enableAs(cur, deployer))
	uassert.Equal(t, ids, gnotif.Active(behalfPath))

	r := gnotif.Render("target/" + behalfPath)
	uassert.True(t, strings.Contains(r, "approval\\_owner · ApprovalRequested · param owner"), r)
	uassert.True(t, strings.Contains(r, "approval\\_approver · ApprovalRequested · param approver"), r)
	for _, id := range []string{o, a} {
		tr := gnotif.Render("trigger/" + id)
		for _, want := range []string{
			"- Title: Approval needed\n",
			"- Body: {amount} ugnot to {payee} \\(grant {grant}\\)\n",
			"- Link: /a/{grant}/{task}\n",
			"- Filter: \n",
		} {
			uassert.True(t, strings.Contains(tr, want), want+" not in:\n"+tr)
		}
	}
	uassert.True(t, strings.Contains(gnotif.Render("trigger/"+o), "- Param: owner\n"))
	uassert.True(t, strings.Contains(gnotif.Render("trigger/"+a), "- Param: approver\n"))
}
