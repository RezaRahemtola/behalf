package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAP2AuthorizeRefusesBadFlags(t *testing.T) {
	key := filepath.Join(t.TempDir(), "k.json")
	os.WriteFile(key, []byte(`{}`), 0o644)
	closed, att := strings.Repeat("ab", 32), strings.Repeat("cd", 64)
	full := []string{"-key", key, "-escrow", "gno.land/r/x/behalf/v0", "-grant", "1", "-payee", "g1x", "-amount", "100000",
		"-payment-id", "p1", "-deadline", "1800000000", "-closed", closed, "-attestation", att}
	with := func(flag, v string) []string {
		out := append([]string(nil), full...)
		for i := range out {
			if out[i] == flag {
				out[i+1] = v
			}
		}
		return out
	}
	for name, args := range map[string][]string{
		"none":         {},
		"no grant":     with("-grant", "0"),
		"no amount":    with("-amount", "0"),
		"upper closed": with("-closed", strings.ToUpper(closed)),
		"short closed": with("-closed", closed[:62]),
		"short att":    with("-attestation", att[:126]),
		"non-hex att":  with("-attestation", strings.Repeat("zz", 64)),
		"extra arg":    append(append([]string(nil), full...), "x"),
	} {
		var out, errb bytes.Buffer
		if code := ap2Authorize(args, &out, &errb); code != 2 || errb.Len() == 0 || out.Len() != 0 {
			t.Errorf("%s: exit %d %q", name, code, errb.String())
		}
	}
	var errb bytes.Buffer
	if code := ap2Authorize(full, &bytes.Buffer{}, &errb); code != 2 || !strings.Contains(errb.String(), "0600") {
		t.Fatalf("world-readable key file: %d %q", code, errb.String())
	}
}
