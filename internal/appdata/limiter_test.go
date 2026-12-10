package appdata

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestLimiterCapsEachAppSeparately(t *testing.T) {
	l := NewLimiter(2)
	r1, ok1 := l.Acquire("a")
	r2, ok2 := l.Acquire("a")
	if !ok1 || !ok2 {
		t.Fatal("the first two slots must be granted")
	}
	if _, ok := l.Acquire("a"); ok {
		t.Fatal("a third concurrent request for the same app must be refused")
	}
	if _, ok := l.Acquire("b"); !ok {
		t.Fatal("another app has its own slots")
	}
	r1()
	if _, ok := l.Acquire("a"); !ok {
		t.Fatal("a released slot must be reusable")
	}
	r2()
}

func TestLimiterReleaseIsIdempotentAndForgetsIdleApps(t *testing.T) {
	l := NewLimiter(1)
	release, _ := l.Acquire("a")
	release()
	release() // a second call must not free someone else's slot
	r2, ok := l.Acquire("a")
	if !ok {
		t.Fatal("slot should be free")
	}
	if _, ok := l.Acquire("a"); ok {
		t.Fatal("double release freed a slot that was in use")
	}
	r2()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.busy) != 0 {
		t.Fatalf("idle apps must not accumulate: %v", l.busy)
	}
}

func TestLimiterNeverExceedsTheCapUnderLoad(t *testing.T) {
	const cap = 5
	l := NewLimiter(cap)
	var running, peak int32
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, ok := l.Acquire("a")
			if !ok {
				return
			}
			n := atomic.AddInt32(&running, 1)
			for {
				p := atomic.LoadInt32(&peak)
				if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
					break
				}
			}
			atomic.AddInt32(&running, -1)
			release()
		}()
	}
	wg.Wait()
	if peak > cap {
		t.Fatalf("peak concurrency %d exceeded the cap %d", peak, cap)
	}
}
