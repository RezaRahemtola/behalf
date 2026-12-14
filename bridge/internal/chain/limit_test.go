package chain

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLimiterPaces(t *testing.T) {
	l := NewLimiter(50, 5, 0)
	ctx := context.Background()
	start := time.Now()
	for range 15 {
		if err := l.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// 5 from the burst, 10 more at 50/s.
	if d := time.Since(start); d < 180*time.Millisecond || d > time.Second {
		t.Fatalf("15 requests took %s", d)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := NewLimiter(0.001, 1, 0).Wait(cctx); err != nil {
		t.Fatal("first token refused:", err)
	}
	l = NewLimiter(0.001, 1, 0)
	l.Wait(ctx)
	if err := l.Wait(cctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("empty bucket with cancelled ctx: %v", err)
	}
}

func TestLimiterPausesAfter429(t *testing.T) {
	l := NewLimiter(1000, 100, 2*time.Second)
	if d := l.Throttled(300 * time.Millisecond); d != 300*time.Millisecond {
		t.Fatalf("Retry-After pause %s", d)
	}
	start := time.Now()
	l.Wait(context.Background())
	if d := time.Since(start); d < 280*time.Millisecond {
		t.Fatalf("request after %s, inside the pause", d)
	}
	if d := l.Throttled(time.Hour); d != 2*time.Second {
		t.Fatalf("Retry-After over max: %s", d)
	}
	l = NewLimiter(1000, 100, 10*time.Second)
	var last time.Duration
	for i := range 5 {
		d := l.Throttled(0)
		if d < minPause || d > 10*time.Second*5/4 || (i > 0 && i < 3 && d < last*3/2) {
			t.Fatalf("backoff %d: %s after %s", i, d, last)
		}
		last = d
	}
	l.OK()
	if d := l.Throttled(0); d > minPause*5/4 {
		t.Fatalf("backoff not reset: %s", d)
	}
}

// A 429 from the node pauses every request of the client, for the
// Retry-After it names.
func TestClientHonours429(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var times []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{"jsonrpc":"2.0","id":"x","result":{}}`))
	}))
	defer srv.Close()
	c, err := New(srv.URL, "dev", WithLimiter(NewLimiter(100, 10, 0)))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Height(context.Background())
	var rl *RateLimitedError
	if !errors.As(err, &rl) || rl.RetryAfter() != time.Second {
		t.Fatalf("429 not reported: %v", err)
	}
	c.Height(context.Background())
	mu.Lock()
	defer mu.Unlock()
	if len(times) != 2 || times[1].Sub(times[0]) < 950*time.Millisecond {
		t.Fatalf("request %d sent %s after the 429", len(times), times[len(times)-1].Sub(times[0]))
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for h, want := range map[string]time.Duration{
		"": 0, "7": 7 * time.Second, " 3 ": 3 * time.Second, "-1": 0, "x": 0,
		now.Add(4 * time.Second).Format(http.TimeFormat): 4 * time.Second,
	} {
		if got := retryAfter(h, now); got != want {
			t.Errorf("%q: %s want %s", h, got, want)
		}
	}
}

func TestHTTPURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://127.0.0.1:26657": "http://127.0.0.1:26657", "https://rpc.example:443": "https://rpc.example:443",
		"tcp://127.0.0.1:26657": "http://127.0.0.1:26657", "127.0.0.1:26657": "http://127.0.0.1:26657",
		"unix:///tmp/x.sock": "", "http:///rpc": "",
	} {
		if got, ok := httpURL(in); got != want || ok != (want != "") {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
}
