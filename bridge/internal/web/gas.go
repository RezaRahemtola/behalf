package web

// GasEntry is the gas wanted and fee (ugnot) the app offers for one owner or
// approver call.
type GasEntry struct {
	Wanted int64 `json:"wanted"`
	Fee    int64 `json:"fee"`
}

// gasUgnotPer1000 is the minimum gas price of gnodev and onyx-1
// (1ugnot/1000gas); the fee is wanted at that price, rounded up.
const gasUgnotPer1000 = 1

// gasUsed is the highest gasUsed measured on the local stack (bridge/e2e
// TestOwnerGas, which fails when the margin below gets thin). Some calls grow
// with realm state, so re-measure before a deploy.
var gasUsed = map[string]int64{
	"OpenGrant":     18_052_002,
	"DelegateGrant": 19_685_421,
	"RevokeGrant":   6_037_504,
	"Withdraw":      8_684_145,
	"Approve":       14_034_677,
	"Reject":        13_708_831,
	"Reclaim":       13_213_855,
	"CreateSession": 1_358_423,
	"RevokeSession": 935_053,
}

// GasTable is /api/config.gas: measured gas × 1.3 rounded up to 100k gas,
// except BindAP2, whose wanted and fee are fixed by the AP2 flow.
func GasTable() map[string]GasEntry {
	t := make(map[string]GasEntry, len(gasUsed)+1)
	for fn, used := range gasUsed {
		wanted := (used*13/10 + 99_999) / 100_000 * 100_000
		t[fn] = GasEntry{Wanted: wanted, Fee: (wanted*gasUgnotPer1000 + 999) / 1000}
	}
	t["BindAP2"] = GasEntry{Wanted: 15_000_000, Fee: 30_000}
	return t
}
