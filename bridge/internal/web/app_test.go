package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func newAppServer(t *testing.T, fsys fstest.MapFS, rl RateLimit) *Server {
	t.Helper()
	if rl.Burst == 0 {
		rl = RateLimit{PerSecond: 1000, Burst: 1000}
	}
	cfg := Config{
		BaseURL: "https://bridge.example", Escrow: escrow, Gnoweb: "https://gnoweb.example",
		ChainID: "dev", Namespace: owner, AgentsRealm: "gno.land/r/" + owner + "/agents/v0",
		Agents: []RealmAgent{{Name: "inference", Realm: "gno.land/r/" + owner + "/agents/inference/v0", Paid: true}},
		App:    &App{RPCPublic: "http://127.0.0.1:26657"}, RateLimit: rl,
		Now: func() time.Time { return now },
	}
	if fsys != nil {
		cfg.AppFS = fsys
	}
	s, err := New(&fakeChain{}, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var builtApp = fstest.MapFS{
	".gitkeep":       {},
	"index.html":     {Data: []byte("<!doctype html><title>Behalf</title>")},
	"assets/x.js":    {Data: []byte("console.log(1)")},
	"assets/x.css":   {Data: []byte("a{}")},
	"assets/f.woff2": {Data: []byte("font")},
	"favicon.svg":    {Data: []byte("<svg/>")},
}

func TestAppServesIndexWithCSP(t *testing.T) {
	h := newAppServer(t, builtApp, RateLimit{}).Handler()
	for _, p := range []string{"/app/", "/app/index.html", "/app/grants/3", "/app/approvals", "/app/a/b/c", "/app/approvals/1.2.3", "/app/grants/7.pay-1.2"} {
		code, body, hdr := get(t, h, p)
		if code != 200 || !strings.Contains(body, "<title>Behalf</title>") {
			t.Errorf("%s: %d %q", p, code, body)
		}
		if ct := hdr.Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Errorf("%s content type %q", p, ct)
		}
		csp := hdr.Get("Content-Security-Policy")
		for _, want := range []string{"script-src 'self'", "style-src 'self'", "connect-src 'self'", "img-src 'self' data:", "frame-ancestors 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s: CSP %q lacks %q", p, csp, want)
			}
		}
		if strings.Contains(csp, "unsafe-") {
			t.Errorf("%s: CSP %q", p, csp)
		}
		if hdr.Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: cache %q", p, hdr.Get("Cache-Control"))
		}
	}
}

func TestAppAssets(t *testing.T) {
	h := newAppServer(t, builtApp, RateLimit{}).Handler()
	for p, ct := range map[string]string{
		"/app/assets/x.js":    "text/javascript; charset=utf-8",
		"/app/assets/x.css":   "text/css; charset=utf-8",
		"/app/assets/f.woff2": "font/woff2",
		"/app/favicon.svg":    "image/svg+xml",
	} {
		code, _, hdr := get(t, h, p)
		if code != 200 || hdr.Get("Content-Type") != ct {
			t.Errorf("%s: %d %q", p, code, hdr.Get("Content-Type"))
		}
		if strings.HasPrefix(p, "/app/assets/") && hdr.Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Errorf("%s: cache %q", p, hdr.Get("Cache-Control"))
		}
		if hdr.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", p)
		}
	}
	// A stale hashed asset is a 404, never the index page.
	for _, p := range []string{"/app/assets/gone.js", "/app/assets/", "/app/missing.png", "/app/.gitkeep"} {
		if code, body, _ := get(t, h, p); code != 404 {
			t.Errorf("%s: %d %q", p, code, body)
		}
	}
}

func TestAppConditionalGet(t *testing.T) {
	h := newAppServer(t, builtApp, RateLimit{}).Handler()
	_, _, hdr := get(t, h, "/app/")
	if hdr.Get("ETag") == "" || hdr.Get("Content-Length") == "" {
		t.Fatalf("headers %v", hdr)
	}
	req := httptest.NewRequest("GET", "/app/grants/3", nil)
	req.Header.Set("If-None-Match", hdr.Get("ETag"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Errorf("conditional GET: %d", rec.Code)
	}
}

func TestAppNotBuilt(t *testing.T) {
	h := newAppServer(t, fstest.MapFS{".gitkeep": {}}, RateLimit{}).Handler()
	for _, p := range []string{"/app/", "/app/grants/3"} {
		code, body, hdr := get(t, h, p)
		if code != http.StatusServiceUnavailable || !strings.Contains(body, "web app not built: make web") || !strings.HasPrefix(hdr.Get("Content-Type"), "text/plain") {
			t.Errorf("%s: %d %q %q", p, code, body, hdr.Get("Content-Type"))
		}
	}
}

func TestAppEmbeddedPlaceholder(t *testing.T) {
	s := newAppServer(t, nil, RateLimit{})
	if code, _, _ := get(t, s.Handler(), "/app/"); code != 200 && code != http.StatusServiceUnavailable {
		t.Errorf("embedded app: %d", code)
	}
}

func TestRootRedirectsToApp(t *testing.T) {
	h := newAppServer(t, builtApp, RateLimit{}).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/app/" {
		t.Errorf("/: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if code, _, _ := get(t, h, "/nope"); code != 404 {
		t.Errorf("/nope: %d", code)
	}
}

func TestAppDisabledByDefault(t *testing.T) {
	h := newServer(t, &fakeChain{}, nil, nil).Handler()
	for _, p := range []string{"/", "/app/", "/api/config"} {
		if code, _, _ := get(t, h, p); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
}

func TestAPIConfig(t *testing.T) {
	h := newAppServer(t, builtApp, RateLimit{}).Handler()
	code, body, hdr := get(t, h, "/api/config")
	if code != 200 || hdr.Get("Content-Type") != "application/json" {
		t.Fatalf("%d %q", code, hdr.Get("Content-Type"))
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"chainId": "dev", "rpcPublic": "http://127.0.0.1:26657", "gnoweb": "https://gnoweb.example",
		"escrow": escrow, "agentsRealm": "gno.land/r/" + owner + "/agents/v0", "namespace": owner,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	gas, _ := got["gas"].(map[string]any)
	for _, fn := range []string{"OpenGrant", "DelegateGrant", "RevokeGrant", "Withdraw", "Approve", "Reject", "BindAP2", "Reclaim", "CreateSession", "RevokeSession"} {
		g, _ := gas[fn].(map[string]any)
		w, _ := g["wanted"].(float64)
		f, _ := g["fee"].(float64)
		if w <= 0 || f < w/1000 {
			t.Errorf("gas %s = %v", fn, gas[fn])
		}
	}
	agents, _ := got["agents"].([]any)
	if a, _ := agents[0].(map[string]any); len(agents) != 1 || a["name"] != "inference" || a["paid"] != true || a["realm"] != "gno.land/r/"+owner+"/agents/inference/v0" {
		t.Errorf("agents %v", got["agents"])
	}
	sz, _ := got["sessionSizing"].(map[string]any)
	if sz["storageAuthorize"] != 370000.0 || sz["storageApproval"] != 410000.0 || sz["authorizeFee"] != 60000.0 || sz["marginPct"] != 20.0 {
		t.Errorf("sessionSizing %v", got["sessionSizing"])
	}
	if g := GasTable(); g["OpenGrant"] != (GasEntry{28_600_000, 28_600}) || g["BindAP2"] != (GasEntry{15_000_000, 30_000}) {
		t.Errorf("gas table %+v", g)
	}
}

func TestAPIConfigRateLimited(t *testing.T) {
	h := newAppServer(t, builtApp, RateLimit{PerSecond: 0.001, Burst: 2}).Handler()
	var codes []int
	for range 11 {
		c, _, _ := get(t, h, "/api/config")
		codes = append(codes, c)
	}
	if codes[9] != 200 || codes[10] != 429 {
		t.Errorf("codes %v", codes)
	}
	// Exhausting the API bucket leaves /api/config reachable.
	h = newAppServer(t, builtApp, RateLimit{PerSecond: 0.001, Burst: 2}).Handler()
	for range 5 {
		get(t, h, "/api/grants")
	}
	if c, _, _ := get(t, h, "/api/config"); c != 200 {
		t.Errorf("config starved by the API bucket: %d", c)
	}
}

func TestAppRPCPublicChecked(t *testing.T) {
	_, err := New(&fakeChain{}, nil, Config{BaseURL: "https://b.example", Escrow: escrow, Gnoweb: "https://g.example", App: &App{}})
	if err == nil || !strings.Contains(err.Error(), "rpcPublic") {
		t.Errorf("err %v", err)
	}
}

// App reads have their own looser bucket: a screen's burst of reads does
// not exhaust the pages' bucket, nor the reverse.
func TestAppReadBucket(t *testing.T) {
	h := newAppServer(t, builtApp, RateLimit{PerSecond: 0.001, Burst: 2}).Handler()
	for i := range 50 {
		if c, _, _ := get(t, h, "/api/tasks/3.x.1"); c == 429 {
			t.Fatalf("read %d limited by the pages' bucket", i)
		}
	}
	n := 0
	for range 20 {
		if c, _, _ := get(t, h, "/api/tasks/3.x.1"); c == 429 {
			n++
		}
	}
	if n == 0 {
		t.Fatal("reads unbounded")
	}
	for range 2 {
		if c, _, _ := get(t, h, "/a/3/3.x.1"); c == 429 {
			t.Fatal("pages' bucket spent by reads")
		}
	}
}
