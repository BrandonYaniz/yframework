// Package registry provides private, deterministic, freeze-once registry and
// topological dependency-graph primitives for yFramework subsystems.
//
// Application and component code cannot import this internal package; public
// packages expose narrow typed registrars and immutable views instead.
package registry

import (
	"fmt"
	"sort"
	"sync"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// FrozenMap stores named entries with duplicate rejection, atomic freeze,
// deterministic sorted enumeration, and concurrent read safety.
type FrozenMap[T any] struct {
	mu      sync.RWMutex
	frozen  bool
	entries map[string]T
	cloneFn func(T) T
}

// NewFrozenMap constructs a new FrozenMap. If cloneFn is non-nil, Get and Snapshot
// return defensive copies so callers cannot mutate internal state.
func NewFrozenMap[T any](cloneFn func(T) T) *FrozenMap[T] {
	return &FrozenMap[T]{
		entries: make(map[string]T),
		cloneFn: cloneFn,
	}
}

// Register adds key -> val, rejecting empty keys, duplicates, and registration after Freeze.
func (m *FrozenMap[T]) Register(key string, val T) error {
	if key == "" {
		return yerrors.New(yerrors.CodeInvalidInput, "registry key must not be empty")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.frozen {
		return yerrors.New(yerrors.CodeFrozen, fmt.Sprintf("cannot register %q in frozen registry", key))
	}
	if _, exists := m.entries[key]; exists {
		return yerrors.New(yerrors.CodeConflict, fmt.Sprintf("duplicate registry key %q", key))
	}
	if m.cloneFn != nil {
		val = m.cloneFn(val)
	}
	m.entries[key] = val
	return nil
}

// Get retrieves key, returning a defensive copy when a clone function was configured.
func (m *FrozenMap[T]) Get(key string) (T, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	val, ok := m.entries[key]
	if !ok {
		var zero T
		return zero, false
	}
	if m.cloneFn != nil {
		return m.cloneFn(val), true
	}
	return val, true
}

// Keys returns all registered keys in deterministic sorted order.
func (m *FrozenMap[T]) Keys() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	keys := make([]string, 0, len(m.entries))
	for k := range m.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Snapshot returns a deterministic slice of all registered values ordered by key.
func (m *FrozenMap[T]) Snapshot() []T {
	m.mu.RLock()
	defer m.mu.RUnlock()
	keys := make([]string, 0, len(m.entries))
	for k := range m.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]T, 0, len(keys))
	for _, k := range keys {
		val := m.entries[k]
		if m.cloneFn != nil {
			val = m.cloneFn(val)
		}
		out = append(out, val)
	}
	return out
}

// Len returns the number of registered entries.
func (m *FrozenMap[T]) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.entries)
}

// Freeze prevents any further registrations.
func (m *FrozenMap[T]) Freeze() {
	m.mu.Lock()
	m.frozen = true
	m.mu.Unlock()
}

// IsFrozen reports whether Freeze has been called.
func (m *FrozenMap[T]) IsFrozen() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.frozen
}
