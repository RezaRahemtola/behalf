package behalf

import (
	"strconv"
	"strings"
	"testing"

	"gno.land/p/nt/uassert/v0"
)

// Synthetic roots 900001 and 9000010 mirror roots 1 and 10: the second's
// decimal id extends the first's.
const (
	gcRootA = uint64(900001)
	gcRootB = uint64(9000010)
)

func putSynth(root uint64, pid, state string, deadline int64) string {
	k := payKey(root, pid)
	holds.Set(k, &Hold{GrantID: root, Payee: payee.String(), Amount: 1, PaymentID: pid, Deadline: deadline, State: state})
	return k
}

func dropSynth(root uint64) {
	var ks []string
	holds.Iterate(rootLo(root), rootHi(root), func(k string, _ any) bool {
		ks = append(ks, k)
		return false
	})
	for _, k := range ks {
		holds.Remove(k)
	}
}

func two(i int) string {
	if i < 10 {
		return "0" + strconv.Itoa(i)
	}
	return strconv.Itoa(i)
}

func TestGCCursorPassesInGraceHolds(t *testing.T) {
	t0 := now()
	old := t0 - settleGrace - 1
	root := &Grant{ID: gcRootA, Root: gcRootA}
	var young, dead []string
	for i := 0; i < 40; i++ {
		young = append(young, putSynth(gcRootA, "a-"+two(i), "captured", t0))
	}
	held := putSynth(gcRootA, "b-held", stateHeld, old)
	for i := 0; i < 6; i++ {
		dead = append(dead, putSynth(gcRootA, "z-"+strconv.Itoa(i), "voided", old))
	}
	// the low end alone (gcScan in-grace holds) would never yield a deletion
	gcSettled(root, t0)
	for _, k := range dead {
		uassert.True(t, holds.Has(k), k)
	}
	uassert.Equal(t, payKey(gcRootA, "a-"+two(gcScan-1))+"\x00", root.GCCursor)
	for i := 0; i < len(young)/gcScan+2; i++ {
		gcSettled(root, t0)
	}
	for _, k := range dead {
		uassert.False(t, holds.Has(k), k)
	}
	for _, k := range young {
		uassert.True(t, holds.Has(k), k)
	}
	uassert.True(t, holds.Has(held))
	// a full pass with nothing left to stop on resets the cursor
	dropSynth(gcRootA)
	putSynth(gcRootA, "c-1", "captured", t0)
	gcSettled(root, t0)
	uassert.Equal(t, "", root.GCCursor)
	dropSynth(gcRootA)
}

func TestGCAndRenderStayInRoot(t *testing.T) {
	t0 := now()
	old := t0 - settleGrace - 1
	a := &Grant{ID: gcRootA, Root: gcRootA, OpenHolds: 1}
	b := &Grant{ID: gcRootB, Root: gcRootB, OpenHolds: 1}
	var bKeys []string
	for i := 0; i < 5; i++ {
		putSynth(gcRootA, "s-"+strconv.Itoa(i), "captured", old)
		bKeys = append(bKeys, putSynth(gcRootB, "s-"+strconv.Itoa(i), "captured", old))
	}
	putSynth(gcRootA, "open-a", stateHeld, t0+60)
	putSynth(gcRootB, "open-b", stateHeld, t0+60)
	for i := 0; i < 4; i++ {
		gcSettled(a, t0)
	}
	n := 0
	holds.Iterate(rootLo(gcRootA), rootHi(gcRootA), func(_ string, _ any) bool {
		n++
		return false
	})
	uassert.Equal(t, 1, n)
	for _, k := range bKeys {
		uassert.True(t, holds.Has(k), k)
	}
	da, db := renderGrant(a), renderGrant(b)
	contains(t, da, "open-a")
	uassert.False(t, strings.Contains(da, "open-b"), da)
	contains(t, db, "open-b")
	uassert.False(t, strings.Contains(db, "open-a"), db)
	dropSynth(gcRootA)
	dropSynth(gcRootB)
}

func TestRenderOpenHoldsScanCap(t *testing.T) {
	t0 := now()
	g := &Grant{ID: gcRootA, Root: gcRootA, OpenHolds: 1}
	for i := 0; i < openHoldScan; i++ {
		putSynth(gcRootA, "a-"+strconv.Itoa(1000+i), "captured", t0)
	}
	putSynth(gcRootA, "z-open", stateHeld, t0+60)
	d := renderGrant(g)
	uassert.False(t, strings.Contains(d, "z-open"), d)
	contains(t, d, "… 1 more")
	holds.Remove(payKey(gcRootA, "a-1000"))
	contains(t, renderGrant(g), "z-open")
	dropSynth(gcRootA)
}
