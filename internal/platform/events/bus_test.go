package events

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestBusSubscribePublishAndUnsubscribe(t *testing.T) {
	bus := NewBus()
	var got []PaymentSucceeded
	var accessCount int

	unsubPay := Subscribe(bus, func(_ context.Context, ev PaymentSucceeded) error {
		got = append(got, ev)
		return nil
	})
	Subscribe(bus, func(_ context.Context, _ AccessChanged) error {
		accessCount++
		return nil
	})

	ev := PaymentSucceeded{
		ProjectID: "proj-1",
		OrderID:   "ord-1",
		OrderCode: 12345,
		Amount:    50000,
		Provider:  "payos",
	}
	if err := bus.Publish(context.Background(), ev); err != nil {
		t.Fatalf("Publish PaymentSucceeded failed: %v", err)
	}
	if len(got) != 1 || got[0] != ev || accessCount != 0 {
		t.Fatalf("unexpected handler calls: got=%+v accessCount=%d", got, accessCount)
	}

	if err := bus.Publish(context.Background(), ItemMutated{ProjectID: "proj-1", ItemID: "it-1", Action: "created"}); err != nil {
		t.Fatalf("Publish ItemMutated failed: %v", err)
	}

	unsubPay()
	if err := bus.Publish(context.Background(), ev); err != nil {
		t.Fatalf("Publish after unsubscribe failed: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("unsubscribed handler was still called: got=%+v", got)
	}
}

func TestBusPropagatesAndJoinsErrors(t *testing.T) {
	bus := NewBus()
	errA := errors.New("boom-a")
	errB := errors.New("boom-b")

	Subscribe(bus, func(context.Context, PaymentSucceeded) error { return errA })
	Subscribe(bus, func(context.Context, PaymentSucceeded) error { return errB })

	err := bus.Publish(context.Background(), PaymentSucceeded{OrderID: "ord-1"})
	if !errors.Is(err, errA) || !errors.Is(err, errB) {
		t.Fatalf("expected joined errors errA and errB, got %v", err)
	}
}

func TestBusConcurrentPublishAndSubscribe(t *testing.T) {
	bus := NewBus()
	var count atomic.Int64
	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unsub := Subscribe(bus, func(context.Context, AccessChanged) error {
				count.Add(1)
				return nil
			})
			defer unsub()
			for j := 0; j < 20; j++ {
				if err := bus.Publish(context.Background(), AccessChanged{ProjectID: "p1", UserID: "u1"}); err != nil {
					t.Errorf("publish failed: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	if count.Load() == 0 {
		t.Fatal("expected concurrent deliveries")
	}
}

func TestNilBusIsSafeNoOp(t *testing.T) {
	var bus *Bus
	unsub := Subscribe(bus, func(context.Context, PaymentSucceeded) error {
		return errors.New("should not run")
	})
	unsub()
	if err := bus.Publish(context.Background(), PaymentSucceeded{}); err != nil {
		t.Fatalf("expected nil from nil bus Publish, got %v", err)
	}
	if err := NewBus().Publish(context.Background(), nil); err != nil {
		t.Fatalf("expected nil from nil event Publish, got %v", err)
	}
}
