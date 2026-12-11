package appdata

import "sync"

// Limiter caps how many requests one app may have running at once, so a busy or abusive site
// cannot use up the shared connection pool. PostgreSQL's per-role connection limit cannot do this,
// because every app reaches the database through the same pooled login.
type Limiter struct {
	max  int
	mu   sync.Mutex
	busy map[string]int
}

// NewLimiter allows max concurrent requests per app.
func NewLimiter(max int) *Limiter {
	return &Limiter{max: max, busy: map[string]int{}}
}

// Acquire reserves a slot for projectID. It returns false when the app is at its limit, and
// otherwise a function that must be called exactly once to give the slot back.
func (l *Limiter) Acquire(projectID string) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy[projectID] >= l.max {
		return nil, false
	}
	l.busy[projectID]++
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.busy[projectID]--; l.busy[projectID] <= 0 {
				delete(l.busy, projectID) // do not keep an entry per app forever
			}
		})
	}, true
}
