package web

import "behalf/bridge/internal/session"

// GasEntry is the gas wanted and fee (ugnot) the app offers for one owner or
// approver call.
type GasEntry struct {
	Wanted int64 `json:"wanted"`
	Fee    int64 `json:"fee"`
}

// gasUgnotPer1000 is the minimum gas price of gnodev and onyx-1
// (1ugnot/1000gas); the fee is wanted at that price, rounded up.
const gasUgnotPer1000 = 1

// gasWanted is about 1.3 × the gasUsed measured with 300 grants, agents
// and holds on chain. Gas grows linearly with the records in the realm's map
// buckets a call touches (~0.5M per 1,000 grants realm-wide, see
// r/behalf grantBuckets), so these need raising as the realm fills.
// CreateSession and RevokeSession are ≥ 1.3 × the highest local measurement;
// BindAP2 is fixed by the AP2 flow. bridge/e2e TestOwnerGas fails when a
// call leaves under 10 % margin.
var gasWanted = map[string]int64{
	"OpenGrant":     28_600_000,
	"DelegateGrant": 36_000_000,
	"Approve":       19_300_000,
	"Reject":        19_300_000,
	"Reclaim":       18_300_000,
	"Withdraw":      12_000_000,
	"RevokeGrant":   9_300_000,
	"CreateSession": 1_800_000,
	"RevokeSession": 1_300_000,
	"BindAP2":       15_000_000,
}

// gasFee overrides wanted × gas price where a flow fixes the fee.
var gasFee = map[string]int64{"BindAP2": 30_000}

// GasTable is /api/config.gas.
func GasTable() map[string]GasEntry {
	t := make(map[string]GasEntry, len(gasWanted))
	for fn, wanted := range gasWanted {
		fee, ok := gasFee[fn]
		if !ok {
			fee = (wanted*gasUgnotPer1000 + 999) / 1000
		}
		t[fn] = GasEntry{Wanted: wanted, Fee: fee}
	}
	return t
}

// SessionSizing is /api/config.sessionSizing: what one action of a session
// key costs its SpendLimit, in ugnot (session.Sizing's constants).
type SessionSizing struct {
	StorageAuthorize int64 `json:"storageAuthorize"`
	StorageApproval  int64 `json:"storageApproval"`
	// AuthorizeFee is the fee of one Authorize tx at the x402 client's
	// offer (2 × 30M gas × gas price), the highest a session pays.
	AuthorizeFee int64 `json:"authorizeFee"`
	MarginPct    int64 `json:"marginPct"`
}

func sessionSizing() SessionSizing {
	return SessionSizing{
		StorageAuthorize: session.StorageAuthorize, StorageApproval: session.StorageApproval,
		AuthorizeFee: 2 * 30_000_000 * gasUgnotPer1000 / 1000, MarginPct: 20,
	}
}
