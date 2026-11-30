package policy

import (
	"testing"

	"gno.land/p/nt/uassert/v0"
	"gno.land/p/nt/urequire/v0"
)

const day = int64(86400)

func baseRules(t *testing.T) Rules {
	m, err := Parse("budget=10000000;period_budget=6000000;max=5000000;approve_above=2000000;period=day;payees=" + addr1)
	urequire.NoError(t, err)
	return m
}

func withExp(m Rules, v int64) Rules { m.Expires = v; return m }
func withNB(m Rules, v int64) Rules  { m.NotBefore = v; return m }
func withMin(m Rules, v int64) Rules { m.Min = v; return m }
func withRec(m Rules, v int) Rules   { m.Recurrence = v; return m }

func TestEvaluateVectors(t *testing.T) {
	m := baseRules(t)
	now := 10*day + 100
	cases := []struct {
		name    string
		m       Rules
		c       Counters
		r       Request
		revoked bool
		want    string
	}{
		{"ok", m, Counters{}, Request{addr1, 1000000, now}, false, ReasonOK},
		{"ok at approve_above", m, Counters{}, Request{addr1, 2000000, now}, false, ReasonOK},
		{"revoked", m, Counters{}, Request{addr1, 1000000, now}, true, ReasonRevoked},
		{"expired", withExp(m, now), Counters{}, Request{addr1, 1000000, now}, false, ReasonExpired},
		{"not yet expired", withExp(m, now+1), Counters{}, Request{addr1, 1000000, now}, false, ReasonOK},
		{"before not_before", withNB(m, now+1), Counters{}, Request{addr1, 1000000, now}, false, ReasonOutsideExecutionDate},
		{"at not_before", withNB(m, now), Counters{}, Request{addr1, 1000000, now}, false, ReasonOK},
		{"payee", m, Counters{}, Request{addr2, 1000000, now}, false, ReasonPayeeNotAllowed},
		{"amount zero", m, Counters{}, Request{addr1, 0, now}, false, ReasonAmountOutOfRange},
		{"amount negative", m, Counters{}, Request{addr1, -5, now}, false, ReasonAmountOutOfRange},
		{"amount > max", m, Counters{}, Request{addr1, 5000001, now}, false, ReasonAmountOutOfRange},
		{"amount < min", withMin(m, 100), Counters{}, Request{addr1, 99, now}, false, ReasonAmountOutOfRange},
		{"budget", m, Counters{Spent: 8000000}, Request{addr1, 2000001, now}, false, ReasonBudgetExceeded},
		{"budget exact", m, Counters{Spent: 8000000}, Request{addr1, 2000000, now}, false, ReasonOK},
		{"budget overflow", m, Counters{Spent: 9223372036854775807}, Request{addr1, 1000, now}, false, ReasonBudgetExceeded},
		{"period budget", m, Counters{Spent: 5000000, PeriodSpent: 5000000, PeriodCount: 1, PeriodStart: 10 * day}, Request{addr1, 1000001, now}, false, ReasonRecurrenceExceeded},
		{"recurrence", withRec(m, 2), Counters{Spent: 2000, PeriodSpent: 2000, PeriodCount: 2, PeriodStart: 10 * day}, Request{addr1, 1000, now}, false, ReasonRecurrenceExceeded},
		{"recurrence last slot", withRec(m, 2), Counters{Spent: 1000, PeriodSpent: 1000, PeriodCount: 1, PeriodStart: 10 * day}, Request{addr1, 1000, now}, false, ReasonOK},
		{"needs approval", m, Counters{}, Request{addr1, 2000001, now}, false, ReasonNeedsApproval},
	}
	for _, c := range cases {
		uassert.Equal(t, c.want, Evaluate(c.m, c.c, c.r, c.revoked), c.name)
	}
}

func TestEvaluatePrecedence(t *testing.T) {
	m := baseRules(t)
	now := 10*day + 100
	full := Counters{Spent: 10000000, PeriodSpent: 6000000, PeriodCount: 9, PeriodStart: 10 * day}
	uassert.Equal(t, ReasonPayeeNotAllowed, Evaluate(m, Counters{}, Request{addr2, 9000000, now}, false))
	uassert.Equal(t, ReasonAmountOutOfRange, Evaluate(m, full, Request{addr1, 6000000, now}, false))
	uassert.Equal(t, ReasonBudgetExceeded, Evaluate(m, full, Request{addr1, 3000000, now}, false))
	c := Counters{Spent: 5000000, PeriodSpent: 5000000, PeriodStart: 10 * day}
	uassert.Equal(t, ReasonRecurrenceExceeded, Evaluate(m, c, Request{addr1, 2500000, now}, false))
	uassert.Equal(t, ReasonRevoked, Evaluate(withExp(m, 1), full, Request{addr2, -1, now}, true))
	e := withNB(withExp(m, 5), 4)
	uassert.Equal(t, ReasonExpired, Evaluate(e, Counters{}, Request{addr2, 1, now}, false))
}

func TestEvaluateDoesNotMutate(t *testing.T) {
	m := baseRules(t)
	c := Counters{Spent: 5, PeriodSpent: 5, PeriodCount: 1, PeriodStart: 3 * day}
	orig := c
	Evaluate(m, c, Request{addr1, 1000, 10 * day}, false)
	uassert.True(t, c == orig)
}

func TestRollAcrossDayBoundary(t *testing.T) {
	m := baseRules(t)
	c := Counters{Spent: 5000000, PeriodSpent: 5000000, PeriodCount: 1, PeriodStart: 10 * day}
	uassert.Equal(t, ReasonRecurrenceExceeded, Evaluate(m, c, Request{addr1, 1500000, 11*day - 1}, false))
	uassert.Equal(t, ReasonOK, Evaluate(m, c, Request{addr1, 1500000, 11 * day}, false))
	r := c.Roll(m, 11*day+5)
	uassert.Equal(t, int64(5000000), r.Spent)
	uassert.Equal(t, int64(0), r.PeriodSpent)
	uassert.Equal(t, 0, r.PeriodCount)
	uassert.Equal(t, 11*day, r.PeriodStart)
	s := c.Roll(m, 10*day+5)
	uassert.True(t, s == c)
}

func TestUnknownPeriodFailsClosed(t *testing.T) {
	m := Rules{Budget: 1000, PeriodBudget: 100, Recurrence: 2, Period: "", Payees: []string{addr1}}
	var c Counters
	c = Apply(m, c, 60, 5)
	uassert.Equal(t, int64(0), c.PeriodStart)
	// far later is still the same window: limits never reset
	uassert.Equal(t, ReasonRecurrenceExceeded, Evaluate(m, c, Request{addr1, 50, 1000 * day}, false))
	c = Apply(m, c, 10, 1000*day)
	uassert.Equal(t, 2, c.PeriodCount)
	uassert.Equal(t, ReasonRecurrenceExceeded, Evaluate(m, c, Request{addr1, 1, 2000 * day}, false))
	c = Release(c, 10, 1000*day, m)
	uassert.Equal(t, int64(60), c.PeriodSpent)
	uassert.Equal(t, 1, c.PeriodCount)
}

func TestApply(t *testing.T) {
	m := baseRules(t)
	c := Apply(m, Counters{}, 1000, 10*day+7)
	uassert.True(t, c == Counters{Spent: 1000, PeriodSpent: 1000, PeriodCount: 1, PeriodStart: 10 * day})
	c = Apply(m, c, 500, 10*day+8)
	uassert.True(t, c == Counters{Spent: 1500, PeriodSpent: 1500, PeriodCount: 2, PeriodStart: 10 * day})
	c = Apply(m, c, 200, 11*day)
	uassert.True(t, c == Counters{Spent: 1700, PeriodSpent: 200, PeriodCount: 1, PeriodStart: 11 * day})
}

func TestRelease(t *testing.T) {
	m := baseRules(t)
	c := Counters{Spent: 1700, PeriodSpent: 200, PeriodCount: 1, PeriodStart: 11 * day}
	in := Release(c, 200, 11*day+50, m)
	uassert.True(t, in == Counters{Spent: 1500, PeriodSpent: 0, PeriodCount: 0, PeriodStart: 11 * day})
	out := Release(c, 500, 10*day+50, m)
	uassert.True(t, out == Counters{Spent: 1200, PeriodSpent: 200, PeriodCount: 1, PeriodStart: 11 * day})
	edge := Release(c, 100, 12*day, m)
	uassert.True(t, edge == Counters{Spent: 1600, PeriodSpent: 200, PeriodCount: 1, PeriodStart: 11 * day})
	fl := Release(Counters{Spent: 10, PeriodSpent: 10, PeriodStart: 11 * day}, 50, 11*day, m)
	uassert.True(t, fl == Counters{PeriodStart: 11 * day})
}

func TestNarrow(t *testing.T) {
	mk := func(s string) Rules {
		r, err := Parse(s)
		urequire.NoError(t, err)
		return r
	}
	p := "payees=" + addr1 + "," + addr2
	parent := mk("budget=1000;sub_max=600;max=100;expires=500;" + p)
	cases := []struct{ name, child, err string }{
		{"ok", "budget=600;max=100;expires=500;sub_max=600;payees=" + addr1, ""},
		{"ok inherit expires", "budget=10;max=50;payees=" + addr2, ""},
		{"budget", "budget=601;max=100;payees=" + addr1, "policy: narrow: budget exceeds parent sub_max"},
		{"payee", "budget=10;max=10;payees=gno.land/r/x/y", "policy: narrow: payee not allowed by parent: gno.land/r/x/y"},
		{"max unset", "budget=10;payees=" + addr1, "policy: narrow: max exceeds parent max"},
		{"max higher", "budget=10;max=101;payees=" + addr1, "policy: narrow: max exceeds parent max"},
		{"expires later", "budget=10;max=10;expires=501;payees=" + addr1, "policy: narrow: expires after parent expires"},
	}
	for _, c := range cases {
		err := Narrow(parent, mk(c.child))
		if c.err == "" {
			uassert.NoError(t, err, c.name)
			continue
		}
		urequire.Error(t, err, c.name)
		uassert.Equal(t, c.err, err.Error(), c.name)
	}
	// sub_max > parent sub_max is unreachable via Parse when budget is capped
	child := mk("budget=10;max=10;payees=" + addr1)
	child.SubMax = 601
	err := Narrow(parent, child)
	urequire.Error(t, err)
	uassert.Equal(t, "policy: narrow: sub_max exceeds parent sub_max", err.Error())

	shop, cafe := "gno.land/r/demo/shop", "gno.land/r/demo/cafe"
	cp := mk("budget=1000;sub_max=500;payees=" + shop + "," + cafe + ";charge=" + shop)
	uassert.NoError(t, Narrow(cp, mk("budget=10;payees="+shop+";charge="+shop)))
	uassert.NoError(t, Narrow(cp, mk("budget=10;payees="+shop+","+cafe)))
	err = Narrow(cp, mk("budget=10;payees="+cafe+";charge="+cafe))
	urequire.Error(t, err)
	uassert.Equal(t, "policy: narrow: charge payee not allowed by parent: "+cafe, err.Error())

	err = Narrow(mk("budget=1000;"+p), mk("budget=1;payees="+addr1))
	urequire.Error(t, err)
	uassert.Equal(t, "policy: narrow: delegation not allowed", err.Error())
	uassert.NoError(t, Narrow(mk("budget=1000;sub_max=500;"+p), mk("budget=500;expires=9;payees="+addr1)))
	uassert.Equal(t, "policy: narrow: delegation not allowed", Narrow(mk("budget=1000;"+p), mk("budget=5000;payees="+addr1)).Error())
}
