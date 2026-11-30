package behalf

import (
	"time"

	"gno.land/p/nt/avl/v0"
)

// maxLogEntries is the number of newest entries kept per grant.
const maxLogEntries = 100

type LogEntry struct {
	At        int64
	Kind      string // authorized | captured | voided | reclaimed | denied | approval_requested | approved | rejected | cancelled
	Reason    string
	Payee     string
	Amount    int64
	PaymentID string
}

type grantLog struct {
	seq     uint64
	entries avl.Tree // idKey(seq) -> *LogEntry
}

var logs avl.Tree // idKey(grant) -> *grantLog

func getLog(gid uint64) *grantLog {
	v := logs.Get(idKey(gid))
	if v == nil {
		return nil
	}
	return v.(*grantLog)
}

func appendLog(gid uint64, kind, reason, payee string, amount int64, paymentID string) {
	l := getLog(gid)
	if l == nil {
		l = &grantLog{}
		logs.Set(idKey(gid), l)
	}
	l.seq++
	l.entries.Set(idKey(l.seq), &LogEntry{
		At: time.Now().Unix(), Kind: kind, Reason: reason, Payee: payee, Amount: amount, PaymentID: paymentID,
	})
	if l.seq > maxLogEntries {
		l.entries.Remove(idKey(l.seq - maxLogEntries))
	}
}

// lastLog returns up to n newest entries of grant gid, newest first.
func lastLog(gid uint64, n int) []*LogEntry {
	var out []*LogEntry
	l := getLog(gid)
	if l == nil {
		return out
	}
	l.entries.ReverseIterateByOffset(0, n, func(_ string, v any) bool {
		out = append(out, v.(*LogEntry))
		return false
	})
	return out
}
