// Package hooks provides synchronous, typed, freeze-once lifecycle and operation hooks.
package hooks

import (
	"context"
	"fmt"
	"sync"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// Point identifies a stable named hook point.
type Point string

// Func executes synchronous hook logic; returning an error aborts subsequent hooks at that point.
type Func func(ctx context.Context, payload any) error

type entry struct {
	owner string
	fn    Func
}

// Registry manages synchronous hooks registered during composition and frozen before runtime.
type Registry struct {
	mu     sync.RWMutex
	frozen bool
	hooks  map[Point][]entry
}

// NewRegistry creates a new hook Registry.
func NewRegistry() *Registry {
	return &Registry{
		hooks: make(map[Point][]entry),
	}
}

// Register attaches a hook function to point before Freeze.
func (r *Registry) Register(point Point, owner string, fn Func) error {
	if point == "" {
		return yerrors.New(yerrors.CodeInvalidInput, "hook point is required")
	}
	if owner == "" {
		return yerrors.New(yerrors.CodeInvalidInput, "hook owner is required")
	}
	if fn == nil {
		return yerrors.New(yerrors.CodeInvalidInput, "hook callback is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return yerrors.New(yerrors.CodeFrozen, fmt.Sprintf("cannot register hook %q after hook registry is frozen", point))
	}
	r.hooks[point] = append(r.hooks[point], entry{owner: owner, fn: fn})
	return nil
}

// Freeze prevents further hook registrations.
func (r *Registry) Freeze() {
	r.mu.Lock()
	r.frozen = true
	r.mu.Unlock()
}

// IsFrozen reports whether the hook registry is frozen.
func (r *Registry) IsFrozen() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.frozen
}

// Run executes all hooks registered for point in deterministic registration order.
func (r *Registry) Run(ctx context.Context, point Point, payload any) error {
	r.mu.RLock()
	list := append([]entry(nil), r.hooks[point]...)
	r.mu.RUnlock()

	for _, e := range list {
		if err := e.fn(ctx, payload); err != nil {
			return err
		}
	}
	return nil
}
