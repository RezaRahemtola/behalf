package chain

import (
	"reflect"
	"testing"
)

func TestParseResults(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []Value
	}{
		{"", nil},
		{`("ok:1/pay-1" string)` + "\n\n", []Value{{`"ok:1/pay-1"`, "string"}}},
		{`(42 uint64)`, []Value{{"42", "uint64"}}},
		{"(\"a) b\\n(c\" string)\n(true bool)\n", []Value{{`"a) b\n(c"`, "string"}, {"true", "bool"}}},
		{`(slice[("x" string)] []string)`, []Value{{`slice[("x" string)]`, "[]string"}}},
	} {
		got, err := ParseResults(tc.in)
		if err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q: got %#v want %#v", tc.in, got, tc.want)
		}
	}
}

func TestParseResultsErrors(t *testing.T) {
	for _, in := range []string{"ok", `("x string)`, `("x")`, `(42)`, `(42 int`} {
		if _, err := ParseResults(in); err == nil {
			t.Errorf("%q: want error", in)
		}
	}
}

func TestFirst(t *testing.T) {
	got, err := First("(\"needs_approval:1.pay-big.1\" string)\n")
	if err != nil || got != "needs_approval:1.pay-big.1" {
		t.Fatalf("got %q, %v", got, err)
	}
	got, err = First("(7 uint64)\n(\"x\" string)")
	if err != nil || got != "7" {
		t.Fatalf("got %q, %v", got, err)
	}
}
