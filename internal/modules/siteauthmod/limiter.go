package siteauthmod

import (
	"sync"
	"time"
)

const (
	rateLimitWindow  = time.Minute
	rateLimitMaxReqs = 15
	rateLimitMaxKeys = 10_000
)

type authRateLimiter struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
}

func newAuthRateLimiter() *authRateLimiter {
	return &authRateLimiter{buckets: make(map[string][]time.Time)}
}

func (l *authRateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-rateLimitWindow)
	if len(l.buckets) > rateLimitMaxKeys {
		for k, times := range l.buckets {
			if len(times) == 0 || times[len(times)-1].Before(cutoff) {
				delete(l.buckets, k)
			}
		}
	}
	existing := l.buckets[key]
	kept := existing[:0]
	for _, ts := range existing {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= rateLimitMaxReqs {
		l.buckets[key] = kept
		return false
	}
	l.buckets[key] = append(kept, now)
	return true
}
