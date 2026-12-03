package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMPPPayRefusesIncompleteFlags(t *testing.T) {
	key := filepath.Join(t.TempDir(), "k.json")
	os.WriteFile(key, []byte(`{}`), 0o644)
	for _, args := range [][]string{
		{"http://x/mpp/inference/t"},
		{"-key", key, "-grant", "1", "http://x/mpp/inference/t"},
		{"-key", key, "-grant", "1", "-escrow", "gno.land/r/x/behalf/v0"},
		{"-key", key, "-grant", "1", "-escrow", "gno.land/r/x/behalf/v0", "http://x/mpp/inference/t"},
		{"-key", key, "-grant", "1", "-escrow", "gno.land/r/x/behalf/v0", "-max-amount", "0", "http://x/mpp/inference/t"},
	} {
		var out, errb bytes.Buffer
		if code := mppPay(args, &out, &errb); code != 2 || errb.Len() == 0 {
			t.Errorf("%v: exit %d %q", args, code, errb.String())
		}
	}
	var errb bytes.Buffer
	mppPay([]string{"-key", key, "-grant", "1", "-escrow", "e", "-max-amount", "100000", "u"}, &bytes.Buffer{}, &errb)
	if !strings.Contains(errb.String(), "0600") {
		t.Fatalf("world-readable key file: %q", errb.String())
	}
}
