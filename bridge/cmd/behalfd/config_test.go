package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRateLimitBurstDefault(t *testing.T) {
	for _, tc := range []struct {
		rl        string
		ps        float64
		burst     int
		wantError bool
	}{
		{`{}`, 5, 20, false},
		{`{"perSecond": 0.5}`, 0.5, 1, false},
		{`{"perSecond": 3.2}`, 3.2, 4, false},
		{`{"perSecond": 2, "burst": 7}`, 2, 7, false},
		{`{"perSecond": -1}`, 0, 0, true},
	} {
		p := filepath.Join(t.TempDir(), "c.json")
		os.WriteFile(p, []byte(`{"listen":"l","rpc":"r","chainId":"dev","agents":[{"name":"a"}],"clients":[{"name":"c"}],"rateLimit":`+tc.rl+`}`), 0o600)
		c, err := loadConfig(p)
		if tc.wantError {
			if err == nil {
				t.Errorf("%s accepted", tc.rl)
			}
			continue
		}
		if err != nil || c.RateLimit.PerSecond != tc.ps || c.RateLimit.Burst != tc.burst {
			t.Errorf("%s: %+v %v", tc.rl, c, err)
		}
	}
}

func TestWebConfigWithKeygen(t *testing.T) {
	dir := t.TempDir()
	var out, errb strings.Builder
	if code := vapidKeygen([]string{"-out", filepath.Join(dir, "vapid.json")}, &out, &errb); code != 0 {
		t.Fatalf("keygen %d: %s", code, errb.String())
	}
	if fi, _ := os.Stat(filepath.Join(dir, "vapid.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if code := vapidKeygen([]string{"-out", filepath.Join(dir, "vapid.json")}, &out, &errb); code == 0 {
		t.Fatal("keygen overwrote an existing file")
	}
	p := filepath.Join(dir, "c.json")
	os.WriteFile(p, []byte(`{"listen":"127.0.0.1:1","rpc":"r","chainId":"dev","escrow":"gno.land/r/x/behalf/v0","agents":[{"name":"a"}],"clients":[{"name":"c"}],
		"web":{"gnoweb":"http://127.0.0.1:8888","gnotif":{"server":"https://gnotif.xyz/onyx"},"push":{"vapidFile":"vapid.json","subject":"mailto:a@b.c","storeFile":"push.json"}}}`), 0o600)
	c, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	wc, err := c.webConfig()
	if err != nil || wc.Push == nil || wc.Push.StoreFile != filepath.Join(dir, "push.json") ||
		!strings.Contains(out.String(), wc.Push.VAPID.PublicKey()) || wc.BaseURL != "http://127.0.0.1:1" {
		t.Fatalf("%+v %v", wc, err)
	}
}
