package policy

import (
	"strings"
	"testing"

	"gno.land/p/nt/uassert/v0"
	"gno.land/p/nt/urequire/v0"
)

const (
	addr1 = "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"
	addr2 = "g1u7y667z64x2h7vc6fmpcprgey4ck233jaww9zq"
)

func TestParseFull(t *testing.T) {
	s := "approve_above=500;budget=1000000;expires=2000;max=900;max_per_call=800;min=10;not_before=1000;payees=" +
		addr1 + ",gno.land/r/demo/shop," + addr2 + ";period=week;period_budget=50000;recurrence=3;ref=order_1-A;sub_max=200000"
	r, err := Parse(s)
	urequire.NoError(t, err)
	uassert.Equal(t, int64(1000000), r.Budget)
	uassert.Equal(t, int64(50000), r.PeriodBudget)
	uassert.Equal(t, int64(10), r.Min)
	uassert.Equal(t, int64(800), r.Max)
	uassert.Equal(t, int64(500), r.ApproveAbove)
	uassert.Equal(t, int64(200000), r.SubMax)
	uassert.Equal(t, "week", r.Period)
	uassert.Equal(t, 3, r.Recurrence)
	uassert.Equal(t, int64(1000), r.NotBefore)
	uassert.Equal(t, int64(2000), r.Expires)
	uassert.Equal(t, "order_1-A", r.Ref)
	urequire.Equal(t, 3, len(r.Payees))
	uassert.Equal(t, addr1, r.Payees[0])
	uassert.Equal(t, "gno.land/r/demo/shop", r.Payees[1])
	uassert.Equal(t, addr2, r.Payees[2])
}

func TestParseMinimalDefaults(t *testing.T) {
	r, err := Parse("budget=100;payees=" + addr1)
	urequire.NoError(t, err)
	uassert.Equal(t, int64(100), r.Budget)
	uassert.Equal(t, "day", r.Period)
	uassert.Equal(t, int64(0), r.Max)
	uassert.Equal(t, 0, r.Recurrence)
	uassert.Equal(t, "", r.Ref)
}

func TestMaxPerCallFold(t *testing.T) {
	r, _ := Parse("budget=100;payees=" + addr1 + ";max=50;max_per_call=30")
	uassert.Equal(t, int64(30), r.Max)
	r, _ = Parse("budget=100;payees=" + addr1 + ";max=20;max_per_call=30")
	uassert.Equal(t, int64(20), r.Max)
	r, _ = Parse("budget=100;payees=" + addr1 + ";max_per_call=30")
	uassert.Equal(t, int64(30), r.Max)
}

func TestMaxPerCallLowerWins(t *testing.T) {
	r, err := Parse("budget=100;payees=" + addr1 + ";max=50;max_per_call=30")
	urequire.NoError(t, err)
	uassert.Equal(t, int64(30), r.Max)
}

func TestRealmPayeeAccepted(t *testing.T) {
	_, err := Parse("budget=100;payees=gno.land/r/demo/my-shop_v1.2")
	uassert.NoError(t, err)
}

func TestRejections(t *testing.T) {
	p := ";payees=" + addr1
	cases := []struct{ name, in, err string }{
		{"empty", "", "policy: budget: required"},
		{"no payees", "budget=100", "policy: payees: required"},
		{"zero budget", "budget=0" + p, "policy: budget: must be > 0"},
		{"dup key", "budget=100;budget=200" + p, "policy: budget: duplicate key"},
		{"unknown key", "budget=100;foo=1" + p, "policy: foo: unknown key"},
		{"empty value", "budget=" + p, "policy: budget: empty value"},
		{"empty entry", "budget=100;;payees=" + addr1, "policy: empty entry"},
		{"no equals", "budget=100;max" + p, "policy: max: missing value"},
		{"space", "budget=100; max=5" + p, "policy: spaces not allowed"},
		{"negative", "budget=-1" + p, "policy: budget: negative"},
		{"non-integer", "budget=1.5" + p, "policy: budget: invalid integer"},
		{"overflow", "budget=9223372036854775808" + p, "policy: budget: invalid integer"},
		{"neg max", "budget=100;max=-5" + p, "policy: max: negative"},
		{"recurrence zero", "budget=100;recurrence=0" + p, "policy: recurrence: must be >= 1"},
		{"recurrence junk", "budget=100;recurrence=x" + p, "policy: recurrence: invalid integer"},
		{"min>max", "budget=100;min=20;max=10" + p, "policy: min: must be <= max"},
		{"min>max_per_call", "budget=100;min=20;max_per_call=10" + p, "policy: min: must be <= max"},
		{"approve==max", "budget=100;max=50;approve_above=50" + p, "policy: approve_above: must be < max"},
		{"approve>max", "budget=100;max=50;approve_above=60" + p, "policy: approve_above: must be < max"},
		{"approve>=max_per_call", "budget=100;max=50;max_per_call=20;approve_above=20" + p, "policy: approve_above: must be < max"},
		{"approve>=budget", "budget=100;approve_above=100" + p, "policy: approve_above: must be < budget"},
		{"period_budget>budget", "budget=100;period_budget=101" + p, "policy: period_budget: must be <= budget"},
		{"sub_max>budget", "budget=100;sub_max=101" + p, "policy: sub_max: must be <= budget"},
		{"expires<=not_before", "budget=100;not_before=5;expires=5" + p, "policy: expires: must be > not_before"},
		{"expires<not_before", "budget=100;not_before=5;expires=4" + p, "policy: expires: must be > not_before"},
		{"bad period", "budget=100;period=month" + p, "policy: period: must be hour, day or week"},
		{"bad ref chars", "budget=100;ref=a/b" + p, "policy: ref: invalid"},
		{"long ref", "budget=100;ref=" + strings.Repeat("a", 65) + p, "policy: ref: invalid"},
		{"tab", "budget=100;\tmax=5" + p, "policy: spaces not allowed"},
		{"newline", "budget=100;max=5\n" + p, "policy: spaces not allowed"},
		{"leading semicolon", ";budget=100" + p, "policy: empty entry"},
		{"trailing semicolon", "budget=100" + p + ";", "policy: empty entry"},
		{"double equals", "budget=1=2" + p, "policy: budget: invalid integer"},
		{"non-ascii ref", "budget=100;ref=\u00e9" + p, "policy: ref: invalid"},
		{"bad checksum payee", "budget=100;payees=g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf1", "policy: payees: invalid payee g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf1"},
		{"short g1 payee", "budget=100;payees=g1jg8mtutu9", "policy: payees: invalid payee g1jg8mtutu9"},
		{"realm dotdot", "budget=100;payees=gno.land/r/a/../b", "policy: payees: invalid payee gno.land/r/a/../b"},
		{"realm empty seg", "budget=100;payees=gno.land/r/a//b", "policy: payees: invalid payee gno.land/r/a//b"},
		{"realm trailing slash", "budget=100;payees=gno.land/r/a/", "policy: payees: invalid payee gno.land/r/a/"},
		{"realm uppercase", "budget=100;payees=gno.land/r/Abc", "policy: payees: invalid payee gno.land/r/Abc"},
		{"realm bad char", "budget=100;payees=gno.land/r/a:b", "policy: payees: invalid payee gno.land/r/a:b"},
		{"bad payee", "budget=100;payees=notanaddress", "policy: payees: invalid payee notanaddress"},
		{"bad realm payee", "budget=100;payees=gno.land/p/x", "policy: payees: invalid payee gno.land/p/x"},
		{"empty payee item", "budget=100;payees=" + addr1 + ",", "policy: payees: invalid payee "},
		{"dup payee", "budget=100;payees=" + addr1 + "," + addr1, "policy: payees: duplicate payee " + addr1},
	}
	for _, c := range cases {
		_, err := Parse(c.in)
		if err == nil {
			t.Errorf("%s: expected error", c.name)
			continue
		}
		uassert.Equal(t, c.err, err.Error(), c.name)
	}
}

func TestBoundaryAccepted(t *testing.T) {
	p := ";payees=" + addr1
	for _, in := range []string{
		"budget=9223372036854775807" + p,
		"budget=100;period_budget=100;sub_max=100;approve_above=99" + p,
		"budget=100;min=10;max=10" + p,
		"budget=100;not_before=5;expires=6" + p,
		"budget=100;ref=" + strings.Repeat("a", 64) + p,
		"budget=100;period=hour" + p,
		"budget=100;min=0;max=0;recurrence=1" + p,
	} {
		_, err := Parse(in)
		uassert.NoError(t, err, in)
	}
}

func TestRoundTrip(t *testing.T) {
	for _, in := range []string{
		"budget=100;payees=" + addr1,
		"max_per_call=30;max=50;payees=gno.land/r/demo/shop," + addr1 + ";budget=1000;period=hour;ref=x;recurrence=2;approve_above=10;sub_max=5;min=1;not_before=1;expires=2;period_budget=40",
	} {
		r1, err := Parse(in)
		urequire.NoError(t, err)
		r2, err := Parse(r1.String())
		urequire.NoError(t, err)
		uassert.Equal(t, r1.String(), r2.String())
		uassert.Equal(t, len(r1.Payees), len(r2.Payees))
		uassert.True(t, r1.Budget == r2.Budget && r1.Max == r2.Max && r1.Min == r2.Min &&
			r1.PeriodBudget == r2.PeriodBudget && r1.ApproveAbove == r2.ApproveAbove && r1.SubMax == r2.SubMax &&
			r1.Period == r2.Period && r1.Recurrence == r2.Recurrence && r1.NotBefore == r2.NotBefore &&
			r1.Expires == r2.Expires && r1.Ref == r2.Ref)
		for i := range r1.Payees {
			uassert.Equal(t, r1.Payees[i], r2.Payees[i])
		}
	}
}

func TestParseCharge(t *testing.T) {
	shop, cafe := "gno.land/r/demo/shop", "gno.land/r/demo/cafe"
	r, err := Parse("budget=100;payees=" + addr1 + "," + shop + "," + cafe + ";charge=" + cafe + "," + shop)
	urequire.NoError(t, err)
	uassert.Equal(t, 2, len(r.Charge))
	uassert.Equal(t, cafe, r.Charge[0])
	s := r.String()
	uassert.Equal(t, "budget=100;charge="+cafe+","+shop+";payees="+addr1+","+shop+","+cafe+";period=day", s)
	r2, err := Parse(s)
	urequire.NoError(t, err)
	uassert.Equal(t, s, r2.String())
	uassert.Equal(t, shop, r2.Charge[1])

	r, err = Parse("budget=100;payees=" + shop)
	urequire.NoError(t, err)
	uassert.Equal(t, 0, len(r.Charge))
	uassert.False(t, strings.Contains(r.String(), "charge"))

	for in, want := range map[string]string{
		"budget=100;payees=" + shop + ";charge=" + addr1:             "policy: charge: not a realm payee " + addr1,
		"budget=100;payees=" + shop + ";charge=" + cafe:              "policy: charge: not in payees " + cafe,
		"budget=100;payees=" + shop + ";charge=" + shop + "," + shop: "policy: charge: duplicate payee " + shop,
		"budget=100;payees=" + shop + ";charge=":                     "policy: charge: empty value",
		"budget=100;payees=" + shop + ";charge=gno.land/p/demo/x":    "policy: charge: not a realm payee gno.land/p/demo/x",
	} {
		_, err := Parse(in)
		urequire.Error(t, err, in)
		uassert.Equal(t, want, err.Error(), in)
	}
}

func TestStringCanonical(t *testing.T) {
	r, _ := Parse("payees=" + addr2 + "," + addr1 + ";max_per_call=30;budget=100")
	uassert.Equal(t, "budget=100;max=30;payees="+addr2+","+addr1+";period=day", r.String())
}

func TestPeriodSeconds(t *testing.T) {
	uassert.Equal(t, int64(3600), PeriodSeconds("hour"))
	uassert.Equal(t, int64(86400), PeriodSeconds("day"))
	uassert.Equal(t, int64(604800), PeriodSeconds("week"))
	uassert.Equal(t, int64(0), PeriodSeconds("month"))
	uassert.Equal(t, int64(0), PeriodSeconds(""))
}
