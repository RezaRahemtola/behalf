// PKGPATH: gno.land/r/test/flow
package flow

import (
	"chain"
	"strings"
	"testing"
	"time"

	"gno.land/p/nt/testutils/v0"
	behalf "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
)

var (
	owner = testutils.TestAddress("owner")
	agent = testutils.TestAddress("agent")
	shop  = testutils.TestAddress("shop")
)

func holdID(r string) string { return strings.TrimPrefix(r, "ok:") }

func main(cur realm) {
	deadline := time.Now().Unix() + 3600
	testing.SetRealm(testing.NewUserRealm(owner))
	testing.SetOriginSend(chain.Coins{{"ugnot", 1000}})
	testing.IssueCoins(chain.PackageAddress("gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"), chain.Coins{{"ugnot", 1000}})
	gid := behalf.OpenGrant(cross(cur), agent, "account", "budget=1000;max=500;approve_above=200;payees="+shop.String(), "", 0)
	println("open:", gid)

	testing.SetRealm(testing.NewUserRealm(agent))
	r := behalf.Authorize(cross(cur), gid, shop.String(), 150, "order-1", deadline, "")
	println("authorize:", r)
	testing.SetRealm(testing.NewUserRealm(shop))
	println("capture:", behalf.Capture(cross(cur), holdID(r)))

	testing.SetRealm(testing.NewUserRealm(agent))
	println("refusal:", behalf.Authorize(cross(cur), gid, shop.String(), 600, "order-2", deadline, ""))
	r = behalf.Authorize(cross(cur), gid, shop.String(), 400, "order-3", deadline, "")
	println("approval request:", r)
	task := strings.TrimPrefix(r, "needs_approval:")

	testing.SetRealm(testing.NewUserRealm(owner))
	println("approve:", behalf.Approve(cross(cur), task))

	testing.SetRealm(testing.NewUserRealm(agent))
	r = behalf.Authorize(cross(cur), gid, shop.String(), 400, "order-3", deadline, "")
	println("retry:", r)
	testing.SetRealm(testing.NewUserRealm(shop))
	println("capture:", behalf.Capture(cross(cur), holdID(r)))
	println(behalf.GetGrant(gid))
}

// Output:
// open: 1
// authorize: ok:1/order-1
// capture: ok
// refusal: amount_out_of_range
// approval request: needs_approval:1.order-3.1
// approve: ok
// retry: ok:1/order-3
// capture: ok
// {"id":1,"owner":"g1damkuetjta047h6lta047h6lta047h6lwwxf76","agent":"g1v9nk2mn5ta047h6lta047h6lta047h6lphdy24","keyType":"account","approver":"g1damkuetjta047h6lta047h6lta047h6lwwxf76","parent":0,"root":1,"rules":"approve_above=200;budget=1000;max=500;payees=g1wd5x7uzlta047h6lta047h6lta047h6lw8qs6c;period=day","spent":550,"periodSpent":550,"periodCount":2,"deposit":1000,"paid":550,"held":0,"revoked":false,"children":[],"expires":0,"ap2Mandate":"","ap2Verifier":"","ap2Live":""}
