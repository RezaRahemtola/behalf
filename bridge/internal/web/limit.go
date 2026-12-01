package web

import (
	"math"
	"strconv"
	"sync"
	"time"
)

type bucket struct {
	tokens float64
	last   time.Time
}

// limiter is a token bucket per key, holding at most max keys: when full,
// keys whose bucket has refilled are dropped, and if none has, new keys are
// refused until one does.
type limiter struct {
	rl  RateLimit
	max int

	mu      sync.Mutex
	buckets map[string]*bucket
}

func newLimiter(rl RateLimit, max int) *limiter {
	return &limiter{rl: rl, max: max, buckets: map[string]*bucket{}}
}

func (l *limiter) refill(b *bucket, now time.Time) {
	b.tokens = math.Min(float64(l.rl.Burst), b.tokens+now.Sub(b.last).Seconds()*l.rl.PerSecond)
	b.last = now
}

func (l *limiter) allow(key string, now time.Time) (bool, time.Duration) {
	if l.rl.PerSecond <= 0 {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= l.max {
			for k, o := range l.buckets {
				if l.refill(o, now); o.tokens >= float64(l.rl.Burst) {
					delete(l.buckets, k)
				}
			}
			if len(l.buckets) >= l.max {
				return false, time.Second
			}
		}
		b = &bucket{tokens: float64(l.rl.Burst), last: now}
		l.buckets[key] = b
	}
	l.refill(b, now)
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	return false, time.Duration((1 - b.tokens) / l.rl.PerSecond * float64(time.Second))
}

func retryAfter(d time.Duration) string {
	return strconv.Itoa(int(math.Ceil(math.Max(1, d.Seconds()))))
}
