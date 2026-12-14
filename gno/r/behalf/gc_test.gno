package behalf

import (
	"strconv"
	"strings"
	"testing"

	"gno.land/p/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/policy/v0"
	"gno.land/p/nt/uassert/v0"
)

// Synthetic roots 900001 and 9000010 mirror roots 1 and 10: the second's
// decimal id extends the first's.
const (
	gcRootA = uint64(900001)
	gcRootB = uint64(9000010)
)

func synthRoot(id uint64) *Grant {
	g := &Grant{ID: id, Root: id, OpenHolds: 1}
	g.setRules(policy.Rules{})
	putGrant(g)
	return g
}

func dropRoot(g *Grant) { delete(grants[g.ID%grantBuckets], g.ID) }

func putSynth(g *Grant, pid, state string, deadline int64) string {
	saveHold(&Hold{GrantID: g.ID, Payee: payee.String(), Amount: 1, PaymentID: pid, Deadline: deadline, State: state})
	return pid
}

func holdsIn(g *Grant) int {
	n := 0
	for b := 0; b < holdBuckets; b++ {
		n += len(g.holds(b))
	}
	return n
}

func two(i int) string {
	if i < 10 {
		return "0" + strconv.Itoa(i)
	}
	return strconv.Itoa(i)
}

func TestGCPassesInGraceHolds(t *testing.T) {
	t0 := now()
	old := t0 - settleGrace - 1
	root := synthRoot(gcRootA)
	var young, dead []string
	for i := 0; i < 40; i++ {
		young = append(young, putSynth(root, "a-"+two(i), "captured", t0))
	}
	held := putSynth(root, "b-held", stateHeld, old)
	for i := 0; i < 6; i++ {
		dead = append(dead, putSynth(root, "z-"+strconv.Itoa(i), "voided", old))
	}
	// in-grace holds examined first move behind the rest: about two passes
	// over all holds collect every dead one
	for i := 0; i < 2*(holdsIn(root)/gcScan+1); i++ {
		gcSettled(root, t0)
	}
	for _, pid := range dead {
		uassert.False(t, hasHold(root, pid), pid)
	}
	for _, pid := range young {
		uassert.True(t, hasHold(root, pid), pid)
	}
	uassert.True(t, hasHold(root, held))
	dropRoot(root)
}

func TestGCAndRenderStayInRoot(t *testing.T) {
	t0 := now()
	old := t0 - settleGrace - 1
	a, b := synthRoot(gcRootA), synthRoot(gcRootB)
	for i := 0; i < 5; i++ {
		putSynth(a, "s-"+strconv.Itoa(i), "captured", old)
		putSynth(b, "s-"+strconv.Itoa(i), "captured", old)
	}
	putSynth(a, "open-a", stateHeld, t0+60)
	putSynth(b, "open-b", stateHeld, t0+60)
	for i := 0; i < 4; i++ {
		gcSettled(a, t0)
	}
	uassert.Equal(t, 1, holdsIn(a))
	uassert.Equal(t, 6, holdsIn(b))
	da, db := renderGrant(a), renderGrant(b)
	contains(t, da, "open-a")
	uassert.False(t, strings.Contains(da, "open-b"), da)
	contains(t, db, "open-b")
	uassert.False(t, strings.Contains(db, "open-a"), db)
	dropRoot(a)
	dropRoot(b)
}

// pidIn returns the first prefix-<n> paymentID in bucket b.
func pidIn(prefix string, b, from int) (string, int) {
	for i := from; ; i++ {
		pid := prefix + strconv.Itoa(i)
		if bucketOf(pid) == b {
			return pid, i
		}
	}
}

func TestRenderOpenHoldsScanCap(t *testing.T) {
	t0 := now()
	g := synthRoot(gcRootA)
	// the page visits buckets in order: fill the first, open in the last
	first, n := "", 0
	for i := 0; i < openHoldScan; i++ {
		var pid string
		pid, n = pidIn("a-", 0, n+1)
		if first == "" {
			first = pid
		}
		putSynth(g, pid, "captured", t0)
	}
	open, _ := pidIn("z-open-", holdBuckets-1, 0)
	putSynth(g, open, stateHeld, t0+60)
	d := renderGrant(g)
	uassert.False(t, strings.Contains(d, open), d)
	contains(t, d, "… 1 more")
	delete(g.holds(0), first)
	contains(t, renderGrant(g), open)
	dropRoot(g)
}

func TestHoldAndApprovalCodecs(t *testing.T) {
	h := &Hold{GrantID: 7, Payee: "gno.land/r/x/y", Amount: 5, PaymentID: "p", Deadline: 9, Ref: "", State: stateHeld, At: 3}
	uassert.Equal(t, encodeHold(h), encodeHold(decodeHold("p", encodeHold(h))))
	h.Ref = "r-1"
	d := decodeHold("p", encodeHold(h))
	uassert.Equal(t, "r-1", d.Ref)
	uassert.Equal(t, "gno.land/r/x/y", d.Payee)
	p := &PreApproval{PaymentID: "q", GrantID: 2, Payee: "g1x", Amount: 4, Deadline: 8, At: 1, Closed: 6, Seq: 11, State: preUsed}
	e := decodePre("q", encodePre(p))
	uassert.Equal(t, encodePre(p), encodePre(e))
	uassert.Equal(t, uint64(11), e.Seq)
	uassert.Equal(t, "g1x", e.Payee)
}
