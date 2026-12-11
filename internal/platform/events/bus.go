package events

import (
	"context"
	"errors"
	"reflect"
	"sync"
)

// PaymentSucceeded is emitted when a payment provider webhook confirms a valid, non-duplicate payment.
type PaymentSucceeded struct {
	ProjectID string
	OrderID   string
	OrderCode int64
	Amount    int64
	Provider  string
}

// AccessChanged is emitted when a user's access to a project changes.
type AccessChanged struct {
	ProjectID string
	UserID    string
}

// ItemMutated is emitted when a CMS content item is created, updated, or deleted.
type ItemMutated struct {
	ProjectID     string
	ContentTypeID string
	ItemID        string
	Action        string
}

// Handler processes a typed domain event.
type Handler[T any] func(ctx context.Context, event T) error

type subscription struct {
	id uint64
	fn func(ctx context.Context, event any) error
}

// Bus is a thread-safe, in-process synchronous typed domain event bus.
type Bus struct {
	mu     sync.RWMutex
	nextID uint64
	subs   map[reflect.Type][]subscription
}

// NewBus constructs a ready-to-use in-process event bus.
func NewBus() *Bus {
	return &Bus{subs: make(map[reflect.Type][]subscription)}
}

// Subscribe registers fn for events of type T and returns an unsubscribe function.
func Subscribe[T any](b *Bus, fn Handler[T]) func() {
	if b == nil || fn == nil {
		return func() {}
	}
	var zero T
	typ := reflect.TypeOf(zero)

	b.mu.Lock()
	b.nextID++
	id := b.nextID
	if b.subs == nil {
		b.subs = make(map[reflect.Type][]subscription)
	}
	b.subs[typ] = append(b.subs[typ], subscription{
		id: id,
		fn: func(ctx context.Context, ev any) error {
			typed, ok := ev.(T)
			if !ok {
				return nil
			}
			return fn(ctx, typed)
		},
	})
	b.mu.Unlock()

	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		list := b.subs[typ]
		for i, sub := range list {
			if sub.id == id {
				b.subs[typ] = append(list[:i], list[i+1:]...)
				if len(b.subs[typ]) == 0 {
					delete(b.subs, typ)
				}
				break
			}
		}
	}
}

// Publish synchronously dispatches event to all subscribers registered for its concrete type.
func (b *Bus) Publish(ctx context.Context, event any) error {
	if b == nil || event == nil {
		return nil
	}
	typ := reflect.TypeOf(event)

	b.mu.RLock()
	list := b.subs[typ]
	snapshot := make([]func(context.Context, any) error, len(list))
	for i, sub := range list {
		snapshot[i] = sub.fn
	}
	b.mu.RUnlock()

	var errs []error
	for _, fn := range snapshot {
		if err := fn(ctx, event); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
