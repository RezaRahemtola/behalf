// PKGPATH: gno.land/r/test/ap2flow
package ap2flow

import (
	"chain"
	"testing"
	"time"

	"gno.land/p/nt/testutils/v0"
	behalf "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
)

// Attestations by the verifier key of bridge/internal/ap2/testdata/attestation-v1.json
// over grant 1, payee shop, amount 100, deadline block time + 3600, no ref.
const (
	mandate  = "6d0f6b3b8c1e2a4f5d7c9e0b1a2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e"
	verifier = "2a5a2f65d750863e5afefce8ddfca8f07edd3b92e653f3f01f40742fa4b0b8dd"
	closed1  = "5ab10563839b416e85cedac2110c0eae32fea0cea67dc0b0bdfe8f43ac74fb82"
	closed2  = "7e206e8ab4dba238f27daed4faaf156743afc1e62564a4dd53e3b539f43b888c"
	sig1     = "3662ec184341d04f8f0375f7f72b260a08d186a6672fa225ee43b31f87e6c118d175b956cefc9d1eda0ad775a291563595f886898f001463417736fae3e22d04" // f-1, closed1
	sig2     = "d1e956b89dbf146040a7fb5410c1f221f39ee3db582380eb951d907582a63efd52b9d686e59836c40be249f23ac93a9fb3a259891e7b9d1b76524cdba5e38401" // f-2, closed2
	shop     = "gno.land/r/test/shop"
)

var (
	owner = testutils.TestAddress("owner")
	agent = testutils.TestAddress("agent")
)

func main(cur realm) {
	deadline := time.Now().Unix() + 3600
	testing.SetRealm(testing.NewUserRealm(owner))
	testing.SetOriginSend(chain.Coins{{"ugnot", 1000}})
	testing.IssueCoins(chain.PackageAddress("gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"), chain.Coins{{"ugnot", 1000}})
	gid := behalf.OpenGrant(cross(cur), agent, "account", "budget=1000;payees="+shop, "", 0)
	behalf.BindAP2(cross(cur), gid, mandate, verifier)

	testing.SetRealm(testing.NewUserRealm(agent))
	println("tampered:", behalf.AuthorizeAP2(cross(cur), gid, shop, 101, "f-1", deadline, "", closed1, sig1))
	println("present:", behalf.AuthorizeAP2(cross(cur), gid, shop, 100, "f-1", deadline, "", closed1, sig1))
	println("second:", behalf.AuthorizeAP2(cross(cur), gid, shop, 100, "f-2", deadline, "", closed2, sig2))
}

// Output:
// tampered: unauthorized
// present: ok:1/f-1
// second: mandate_in_use

// Events:
// [
//   {
//     "type": "GrantOpened",
//     "attrs": [
//       {
//         "key": "id",
//         "value": "1"
//       },
//       {
//         "key": "owner",
//         "value": "g1damkuetjta047h6lta047h6lta047h6lwwxf76"
//       },
//       {
//         "key": "agent",
//         "value": "g1v9nk2mn5ta047h6lta047h6lta047h6lphdy24"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
//   },
//   {
//     "type": "AP2Bound",
//     "attrs": [
//       {
//         "key": "grant",
//         "value": "1"
//       },
//       {
//         "key": "mandate",
//         "value": "6d0f6b3b8c1e2a4f5d7c9e0b1a2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e"
//       },
//       {
//         "key": "verifier",
//         "value": "2a5a2f65d750863e5afefce8ddfca8f07edd3b92e653f3f01f40742fa4b0b8dd"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
//   },
//   {
//     "type": "Denied",
//     "attrs": [
//       {
//         "key": "grant",
//         "value": "1"
//       },
//       {
//         "key": "payee",
//         "value": "gno.land/r/test/shop"
//       },
//       {
//         "key": "amount",
//         "value": "101"
//       },
//       {
//         "key": "paymentId",
//         "value": "f-1"
//       },
//       {
//         "key": "agent",
//         "value": "g1v9nk2mn5ta047h6lta047h6lta047h6lphdy24"
//       },
//       {
//         "key": "owner",
//         "value": "g1damkuetjta047h6lta047h6lta047h6lwwxf76"
//       },
//       {
//         "key": "reason",
//         "value": "unauthorized"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
//   },
//   {
//     "type": "HoldAuthorized",
//     "attrs": [
//       {
//         "key": "hold",
//         "value": "1/f-1"
//       },
//       {
//         "key": "grant",
//         "value": "1"
//       },
//       {
//         "key": "payee",
//         "value": "gno.land/r/test/shop"
//       },
//       {
//         "key": "amount",
//         "value": "100"
//       },
//       {
//         "key": "paymentId",
//         "value": "f-1"
//       },
//       {
//         "key": "agent",
//         "value": "g1v9nk2mn5ta047h6lta047h6lta047h6lphdy24"
//       },
//       {
//         "key": "owner",
//         "value": "g1damkuetjta047h6lta047h6lta047h6lwwxf76"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
//   },
//   {
//     "type": "AP2Presented",
//     "attrs": [
//       {
//         "key": "hold",
//         "value": "1/f-1"
//       },
//       {
//         "key": "grant",
//         "value": "1"
//       },
//       {
//         "key": "mandate",
//         "value": "6d0f6b3b8c1e2a4f5d7c9e0b1a2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e"
//       },
//       {
//         "key": "closed",
//         "value": "5ab10563839b416e85cedac2110c0eae32fea0cea67dc0b0bdfe8f43ac74fb82"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
//   },
//   {
//     "type": "Denied",
//     "attrs": [
//       {
//         "key": "grant",
//         "value": "1"
//       },
//       {
//         "key": "payee",
//         "value": "gno.land/r/test/shop"
//       },
//       {
//         "key": "amount",
//         "value": "100"
//       },
//       {
//         "key": "paymentId",
//         "value": "f-2"
//       },
//       {
//         "key": "agent",
//         "value": "g1v9nk2mn5ta047h6lta047h6lta047h6lphdy24"
//       },
//       {
//         "key": "owner",
//         "value": "g1damkuetjta047h6lta047h6lta047h6lwwxf76"
//       },
//       {
//         "key": "reason",
//         "value": "mandate_in_use"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
//   }
// ]
