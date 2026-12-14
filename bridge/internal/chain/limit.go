package chain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	rpctypes "github.com/gnolang/gno/tm2/pkg/bft/rpc/lib/types"
)

// Limiter paces the requests of every caller sharing it: a token bucket, and
// after an HTTP 429 a pause that holds every request back until the node's
// Retry-After (else a doubling backoff up to MaxPause) has passed.
type Limiter struct {
	rate     float64 // tokens per second
	burst    float64
	maxPause time.Duration

	mu     sync.Mutex
	tokens float64
	last   time.Time
	until  time.Time     // no request before
	pause  time.Duration // next pause without Retry-After; 0 = minPause
}

const minPause = 2 * time.Second

// NewLimiter allows perSecond requests on average with bursts of burst; a 429
// without Retry-After pauses for 2s, doubling up to maxPause (default 60s).
func NewLimiter(perSecond float64, burst int, maxPause time.Duration) *Limiter {
	if maxPause <= 0 {
		maxPause = time.Minute
	}
	b := float64(max(burst, 1))
	return &Limiter{rate: perSecond, burst: b, tokens: b, maxPause: maxPause, last: time.Now()}
}

// Wait blocks until a request may go out or ctx ends.
func (l *Limiter) Wait(ctx context.Context) error {
	for {
		d := l.reserve(time.Now())
		if d == 0 {
			return nil
		}
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// reserve takes a token and returns 0, or returns how long to wait.
func (l *Limiter) reserve(now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Before(l.until) {
		return l.until.Sub(now)
	}
	if l.rate <= 0 {
		return 0
	}
	l.tokens = min(l.burst, l.tokens+now.Sub(l.last).Seconds()*l.rate)
	l.last = now
	if l.tokens >= 1 {
		l.tokens--
		return 0
	}
	return time.Duration((1 - l.tokens) / l.rate * float64(time.Second))
}

// Throttled records a 429 and returns the pause it set: retryAfter when
// given (capped at MaxPause), else the doubling backoff, with jitter.
func (l *Limiter) Throttled(retryAfter time.Duration) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	d := retryAfter
	if d <= 0 {
		d = max(l.pause, minPause)
		l.pause = min(2*d, l.maxPause)
		d += rand.N(d/4 + 1)
	}
	d = min(d, l.maxPause)
	if u := time.Now().Add(d); u.After(l.until) {
		l.until = u
	}
	// The bucket restarts empty so the pause does not end in a burst.
	l.tokens, l.last = 0, l.until
	return d
}

// OK resets the backoff after a request the node accepted.
func (l *Limiter) OK() {
	l.mu.Lock()
	l.pause = 0
	l.mu.Unlock()
}

// RateLimitedError is an HTTP 429 from the node.
type RateLimitedError struct {
	Wait time.Duration // the pause the client applies before its next request
}

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("rpc rate limited (HTTP 429), retry in %s", e.Wait.Round(time.Millisecond))
}

// RetryAfter is how long the caller should hold off.
func (e *RateLimitedError) RetryAfter() time.Duration { return e.Wait }

// retryAfter parses a Retry-After header (seconds or HTTP date).
func retryAfter(h string, now time.Time) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	if s, err := strconv.Atoi(h); err == nil {
		return time.Duration(max(s, 0)) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		return max(t.Sub(now), 0)
	}
	return 0
}

// limitedCaller is a JSON-RPC over HTTP caller (rpcclient.Client) that waits
// on a Limiter before every request, one batch counting as one.
type limitedCaller struct {
	url string
	hc  *http.Client
	lim *Limiter
}

var (
	errIDMismatch = errors.New("http request / response ID mismatch")
	errBatchSize  = errors.New("invalid http batch response size")
)

func (c *limitedCaller) SendRequest(ctx context.Context, req rpctypes.RPCRequest) (*rpctypes.RPCResponse, error) {
	var resp *rpctypes.RPCResponse
	if err := c.send(ctx, req, &resp); err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("empty rpc response")
	}
	if req.ID != resp.ID {
		if (resp.ID == nil || resp.ID.String() == "") && resp.Error != nil {
			return nil, resp.Error
		}
		return nil, errIDMismatch
	}
	return resp, nil
}

func (c *limitedCaller) SendBatch(ctx context.Context, reqs rpctypes.RPCRequests) (rpctypes.RPCResponses, error) {
	var resps rpctypes.RPCResponses
	if err := c.send(ctx, reqs, &resps); err != nil {
		return nil, err
	}
	if len(resps) != len(reqs) {
		return nil, errBatchSize
	}
	for i, r := range resps {
		if reqs[i].ID != r.ID {
			if (r.ID == nil || r.ID.String() == "") && r.Error != nil {
				return nil, r.Error
			}
			return nil, errIDMismatch
		}
	}
	return resps, nil
}

func (c *limitedCaller) Close() error { return nil }

func (c *limitedCaller) send(ctx context.Context, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("unable to JSON-marshal the request, %w", err)
	}
	if err := c.lim.Wait(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("unable to create request, %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("unable to send request, %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return &RateLimitedError{Wait: c.lim.Throttled(retryAfter(resp.Header.Get("Retry-After"), time.Now()))}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("invalid status code received, %d", resp.StatusCode)
	}
	c.lim.OK()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("unable to read response body, %w", err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("unable to unmarshal response body, %w", err)
	}
	return nil
}
