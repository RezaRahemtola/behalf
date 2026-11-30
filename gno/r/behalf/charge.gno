package behalf

import (
	"chain/runtime/unsafe"
	"strconv"
	"strings"
	"time"

	"gno.land/p/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/policy/v0"
)

const chargeWindow = 3600

var lastCharge uint64

// chargeSigned reports whether the tx is signed by g's agent: a session grant's
// session key signing for the owner, or an account grant's agent itself.
func chargeSigned(g *Grant) bool {
	pk, sess := isSession()
	origin := unsafe.OriginCaller()
	if g.KeyType == "session" {
		return sess && pk == g.Agent && origin == g.Owner
	}
	return !sess && origin == g.Agent
}

func nextChargeID() string {
	for {
		lastCharge++
		id := "charge-" + strconv.FormatUint(lastCharge, 10)
		if !payments.Has(id) && !pre.Has(id) {
			return id
		}
	}
}

// Charge lets a payee realm take amount from grant gid in one call, in a tx
// signed by the grant's agent. The calling realm is the payee. Returns
// "ok:<holdID>" with funds already paid, "needs_approval:<taskID>" or a reason.
// After approval the agent completes it with Authorize on the returned task's
// paymentID and the realm captures.
func Charge(cur realm, gid uint64, amount int64, ref string) string {
	prev := cur.Previous()
	payee := prev.PkgPath()
	if prev.IsUser() || !strings.HasPrefix(payee, "gno.land/r/") {
		return reasonUnauth
	}
	leaf := getGrant(gid)
	if leaf == nil {
		return reasonNotFound
	}
	if !chargeSigned(leaf) {
		return reasonUnauth
	}
	checkRef(ref)
	if len(payee) > maxPayeeLen || !policy.ValidPayee(payee) {
		panic("behalf: invalid payee")
	}
	now := time.Now().Unix()
	r := placeHold(cur, leaf, payee, amount, nextChargeID(), now+chargeWindow, ref, now)
	if !strings.HasPrefix(r, "ok:") {
		return r
	}
	id, _ := strconv.ParseUint(r[3:], 10, 64)
	payOut(cur, getHold(id))
	return r
}
