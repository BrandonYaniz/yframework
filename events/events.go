// Package events provides a typed, synchronous in-process event bus with
// freeze-once registration and structured error reporting.
package events

import (
	"context"
	"fmt"
	"sync"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/logging"
)

// Envelope wraps a typed in-process event with its stable name.
type Envelope struct {
	Name    string
	Payload any
}

// Handler processes a synchronous in-process event.
type Handler func(ctx context.Context, payload any) error

type subscription struct {
	subscriber string
	handler    Handler
}

// Bus coordinates synchronous in-process event subscribers.
// Subscribers register during composition before Freeze; critical durability
// must never depend on optional event subscribers.
type Bus struct {
	mu     sync.RWMutex
	frozen bool
	logger logging.Logger
	subs   map[string][]subscription
}

// NewBus creates a new synchronous event Bus.
func NewBus(logger logging.Logger) *Bus {
	return &Bus{
		logger: logger,
		subs:   make(map[string][]subscription),
	}
}

// Subscribe registers a named subscriber for eventName prior to Freeze.
func (b *Bus) Subscribe(eventName, subscriber string, h Handler) error {
	if eventName == "" {
		return yerrors.New(yerrors.CodeInvalidInput, "event name is required")
	}
	if subscriber == "" {
		return yerrors.New(yerrors.CodeInvalidInput, "event subscriber name is required")
	}
	if h == nil {
		return yerrors.New(yerrors.CodeInvalidInput, "event handler is required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.frozen {
		return yerrors.New(yerrors.CodeFrozen, fmt.Sprintf("cannot subscribe to event %q after event bus is frozen", eventName))
	}
	b.subs[eventName] = append(b.subs[eventName], subscription{
		subscriber: subscriber,
		handler:    h,
	})
	return nil
}

// Freeze locks subscriber registration so Publish can run lock-free on immutable slices.
func (b *Bus) Freeze() {
	b.mu.Lock()
	b.frozen = true
	b.mu.Unlock()
}

// IsFrozen reports whether the event bus is frozen.
func (b *Bus) IsFrozen() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.frozen
}

// Publish dispatches eventName synchronously to all subscribers in registration order.
// Subscriber failures are logged with event.subscriber.failed and returned without
// preventing subsequent subscribers from running.
func (b *Bus) Publish(ctx context.Context, eventName string, payload any) []error {
	b.mu.RLock()
	list := append([]subscription(nil), b.subs[eventName]...)
	b.mu.RUnlock()

	var errs []error
	for _, sub := range list {
		if err := sub.handler(ctx, payload); err != nil {
			errs = append(errs, err)
			if b.logger != nil {
				b.logger.Error(ctx, "event.subscriber.failed", "event subscriber returned error",
					logging.String("event_name", eventName),
					logging.String("subscriber", sub.subscriber),
					logging.Err(err),
				)
			}
		}
	}
	return errs
}

// SubscribeTyped registers a strongly typed event handler on bus.
func SubscribeTyped[T any](bus *Bus, eventName, subscriber string, fn func(ctx context.Context, payload T) error) error {
	if fn == nil {
		return yerrors.New(yerrors.CodeInvalidInput, "typed event handler is required")
	}
	return bus.Subscribe(eventName, subscriber, func(ctx context.Context, raw any) error {
		typed, ok := raw.(T)
		if !ok {
			return yerrors.New(yerrors.CodeInternal, fmt.Sprintf("event %q payload type mismatch", eventName))
		}
		return fn(ctx, typed)
	})
}
