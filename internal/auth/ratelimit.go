package auth

import (
	"sync"
	"time"
)

// RateLimiter throttles login attempts. Each key (a client address) gets
// `max` attempts per `window`; on top of that all keys together share a
// larger budget, so an attacker who rotates addresses still cannot guess
// faster than the global rate.
//
// An attempt is counted when it starts (Attempt), not when it fails: checking
// first and recording the failure afterwards lets any number of parallel
// requests through the check before the first one is recorded.
type RateLimiter struct {
	max       int
	globalMax int
	window    time.Duration
	now       func() time.Time

	mu       sync.Mutex
	attempts map[string][]time.Time
	global   []time.Time
	swept    time.Time
}

// maxTrackedKeys bounds memory when many distinct addresses fail.
const maxTrackedKeys = 4096

// NewRateLimiter allows `max` attempts per key and 10×max across all keys
// per window.
func NewRateLimiter(max int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		max:       max,
		globalMax: max * 10,
		window:    window,
		now:       time.Now,
		attempts:  make(map[string][]time.Time),
	}
}

// Attempt records an attempt for key and reports whether it may proceed.
// When it returns false nothing is recorded and the caller must reject the
// request without doing the expensive password check.
func (r *RateLimiter) Attempt(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	r.sweep(now)

	r.global = prune(r.global, now.Add(-r.window))
	recent := r.recent(key, now)
	if len(recent) >= r.max || len(r.global) >= r.globalMax {
		return false
	}
	if _, tracked := r.attempts[key]; !tracked && len(r.attempts) >= maxTrackedKeys {
		return false // table full of other failing keys: fail closed
	}
	r.attempts[key] = append(recent, now)
	r.global = append(r.global, now)
	return true
}

// Allow reports whether an attempt for key would be permitted, without
// recording one.
func (r *RateLimiter) Allow(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	r.global = prune(r.global, now.Add(-r.window))
	return len(r.recent(key, now)) < r.max && len(r.global) < r.globalMax
}

// Fail records a failed attempt for key. Kept for callers that count
// failures separately; Attempt already records the attempt itself.
func (r *RateLimiter) Fail(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	r.attempts[key] = append(r.recent(key, now), now)
}

// Reset forgets key's attempts (called after a successful login, so an admin
// who mistyped a few times is not locked out by their own success).
func (r *RateLimiter) Reset(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.attempts, key)
}

// RetryAfter returns how long until key may try again; zero if it may now.
func (r *RateLimiter) RetryAfter(key string) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var wait time.Duration
	if recent := r.recent(key, now); len(recent) >= r.max {
		wait = recent[0].Add(r.window).Sub(now)
	}
	r.global = prune(r.global, now.Add(-r.window))
	if len(r.global) >= r.globalMax {
		if g := r.global[0].Add(r.window).Sub(now); g > wait {
			wait = g
		}
	}
	return wait
}

// recent returns (and prunes to) key's attempts inside the window. Caller
// holds the lock.
func (r *RateLimiter) recent(key string, now time.Time) []time.Time {
	kept := prune(r.attempts[key], now.Add(-r.window))
	if len(kept) == 0 {
		delete(r.attempts, key)
		return nil
	}
	r.attempts[key] = kept
	return kept
}

// sweep drops keys whose attempts have all aged out. Without it a key that
// never returns would stay in the map forever. Caller holds the lock.
func (r *RateLimiter) sweep(now time.Time) {
	if now.Sub(r.swept) < r.window {
		return
	}
	r.swept = now
	cutoff := now.Add(-r.window)
	for k, ts := range r.attempts {
		if len(prune(ts, cutoff)) == 0 {
			delete(r.attempts, k)
		}
	}
}

func prune(ts []time.Time, cutoff time.Time) []time.Time {
	kept := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	return kept
}
