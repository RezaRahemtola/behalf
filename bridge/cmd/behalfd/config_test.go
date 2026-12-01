package main

import (
	"os"
	"path/filepath"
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
