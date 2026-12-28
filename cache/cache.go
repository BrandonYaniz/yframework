// Package cache implements yFramework's central cache manager managing isolated
// typed repository caches with idle/absolute/negative TTLs, LRU eviction,
// per-key singleflight load suppression, and Normal/Reduced/Hold purge modes.
package cache

import (
	"container/list"
	"context"
	"fmt"
	"sync"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// PurgeMode controls whether ordinary purges on delayed-purge-eligible caches
// execute immediately or after a bounded delay.
type PurgeMode string

const (
	PurgeModeNormal  PurgeMode = "normal"
	PurgeModeReduced PurgeMode = "reduced"
	PurgeModeHold    PurgeMode = "hold"
)

// ManagerOptions configures the central cache manager.
type ManagerOptions struct {
	InitialMode     PurgeMode
	ReducedPurgeTTL time.Duration
	HoldPurgeTTL    time.Duration
	Now             func() time.Time
}

type managedCache interface {
	Name() string
	Cleanup(now time.Time) int
	PurgeAllHard()
}

// Manager coordinates purge modes and periodic cleanup across all registered typed caches.
type Manager struct {
	mu              sync.RWMutex
	mode            PurgeMode
	reducedPurgeTTL time.Duration
	holdPurgeTTL    time.Duration
	now             func() time.Time
	caches          map[string]managedCache
}

// NewManager validates purge-mode TTL invariants and creates a cache Manager.
func NewManager(opts ManagerOptions) (*Manager, error) {
	if opts.InitialMode == "" {
		opts.InitialMode = PurgeModeNormal
	}
	switch opts.InitialMode {
	case PurgeModeNormal, PurgeModeReduced, PurgeModeHold:
	default:
		return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("invalid cache purge mode %q", opts.InitialMode))
	}
	if opts.ReducedPurgeTTL < 0 {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, "reduced_purge_ttl must be non-negative")
	}
	if opts.HoldPurgeTTL <= opts.ReducedPurgeTTL {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, "hold_purge_ttl must be strictly greater than reduced_purge_ttl")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Manager{
		mode:            opts.InitialMode,
		reducedPurgeTTL: opts.ReducedPurgeTTL,
		holdPurgeTTL:    opts.HoldPurgeTTL,
		now:             opts.Now,
		caches:          make(map[string]managedCache),
	}, nil
}

// Mode returns the current application-wide purge mode.
func (m *Manager) Mode() PurgeMode {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.mode
}

// SetMode changes the active purge mode for future ordinary purge requests.
// Already-scheduled delayed purges keep their original purge_after timestamps.
func (m *Manager) SetMode(mode PurgeMode) error {
	switch mode {
	case PurgeModeNormal, PurgeModeReduced, PurgeModeHold:
	default:
		return yerrors.New(yerrors.CodeInvalidInput, fmt.Sprintf("invalid cache purge mode %q", mode))
	}
	m.mu.Lock()
	m.mode = mode
	m.mu.Unlock()
	return nil
}

func (m *Manager) purgeDelay() time.Duration {
	m.mu.RLock()
	defer m.mu.RUnlock()
	switch m.mode {
	case PurgeModeReduced:
		return m.reducedPurgeTTL
	case PurgeModeHold:
		return m.holdPurgeTTL
	default:
		return 0
	}
}

// Cleanup runs lazy/scheduled expiration and eligible delayed purges across all managed caches.
func (m *Manager) Cleanup() int {
	now := m.now()
	m.mu.RLock()
	list := make([]managedCache, 0, len(m.caches))
	for _, c := range m.caches {
		list = append(list, c)
	}
	m.mu.RUnlock()

	removed := 0
	for _, c := range list {
		removed += c.Cleanup(now)
	}
	return removed
}

// Options configures a single isolated typed Cache.
type Options struct {
	Name              string
	MaxEntries        int
	IdleTTL           time.Duration
	AbsoluteTTL       time.Duration
	NegativeTTL       time.Duration
	AllowDelayedPurge bool
}

type cacheEntry[K comparable, V any] struct {
	key        K
	value      V
	negative   bool
	loadedAt   time.Time
	lastAccess time.Time
	elem       *list.Element
}

type inflightCall[V any] struct {
	wg    sync.WaitGroup
	val   V
	found bool
	err   error
}

// Cache is an isolated, repository-owned typed cache with LRU eviction, TTL timers,
// per-key singleflight load suppression, and safe hard/delayed purge semantics.
type Cache[K comparable, V any] struct {
	manager *Manager
	opts    Options

	mu            sync.Mutex
	items         map[K]*cacheEntry[K, V]
	lru           *list.List
	pendingPurges map[K]time.Time
	inflight      map[K]*inflightCall[V]
}

// NewCache registers and returns an isolated typed Cache under manager.
func NewCache[K comparable, V any](manager *Manager, opts Options) (*Cache[K, V], error) {
	if manager == nil {
		return nil, yerrors.New(yerrors.CodeInvalidInput, "cache manager is required")
	}
	if opts.Name == "" {
		return nil, yerrors.New(yerrors.CodeInvalidInput, "cache name is required")
	}
	if opts.MaxEntries <= 0 {
		opts.MaxEntries = 1000
	}
	if opts.AbsoluteTTL <= 0 {
		opts.AbsoluteTTL = 30 * time.Minute
	}
	if opts.IdleTTL <= 0 || opts.IdleTTL > opts.AbsoluteTTL {
		opts.IdleTTL = opts.AbsoluteTTL
	}

	c := &Cache[K, V]{
		manager:       manager,
		opts:          opts,
		items:         make(map[K]*cacheEntry[K, V]),
		lru:           list.New(),
		pendingPurges: make(map[K]time.Time),
		inflight:      make(map[K]*inflightCall[V]),
	}

	manager.mu.Lock()
	defer manager.mu.Unlock()
	if _, exists := manager.caches[opts.Name]; exists {
		return nil, yerrors.New(yerrors.CodeConflict, fmt.Sprintf("duplicate cache name %q", opts.Name))
	}
	manager.caches[opts.Name] = c
	return c, nil
}

func (c *Cache[K, V]) Name() string { return c.opts.Name }

// Get retrieves key if present and unexpired, updating LRU recency and idle TTL.
// Returns (value, hit, isNegative).
func (c *Cache[K, V]) Get(key K) (V, bool, bool) {
	now := c.manager.now()
	c.mu.Lock()
	defer c.mu.Unlock()

	c.applyEligiblePurgeLocked(key, now)

	entry, ok := c.items[key]
	if !ok {
		var zero V
		return zero, false, false
	}
	if c.isExpiredLocked(entry, now) {
		c.removeLocked(entry)
		var zero V
		return zero, false, false
	}

	entry.lastAccess = now
	c.lru.MoveToFront(entry.elem)
	return entry.value, true, entry.negative
}

// Set stores a positive value in the cache, evicting LRU entries if at capacity.
func (c *Cache[K, V]) Set(key K, val V) {
	c.setInternal(key, val, false)
}

// SetNegative records a cached miss when NegativeTTL > 0.
func (c *Cache[K, V]) SetNegative(key K) {
	if c.opts.NegativeTTL <= 0 {
		return
	}
	var zero V
	c.setInternal(key, zero, true)
}

func (c *Cache[K, V]) setInternal(key K, val V, negative bool) {
	now := c.manager.now()
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.pendingPurges, key)
	if existing, ok := c.items[key]; ok {
		existing.value = val
		existing.negative = negative
		existing.loadedAt = now
		existing.lastAccess = now
		c.lru.MoveToFront(existing.elem)
		return
	}

	for len(c.items) >= c.opts.MaxEntries {
		oldest := c.lru.Back()
		if oldest == nil {
			break
		}
		c.removeLocked(oldest.Value.(*cacheEntry[K, V]))
	}

	entry := &cacheEntry[K, V]{
		key:        key,
		value:      val,
		negative:   negative,
		loadedAt:   now,
		lastAccess: now,
	}
	entry.elem = c.lru.PushFront(entry)
	c.items[key] = entry
}

// GetOrLoad returns a cached value or suppresses concurrent loads for the same key.
// loader returns (value, found, err). If found==false and NegativeTTL>0, a negative entry is cached.
func (c *Cache[K, V]) GetOrLoad(ctx context.Context, key K, loader func(context.Context) (V, bool, error)) (V, bool, error) {
	if val, hit, neg := c.Get(key); hit {
		return val, !neg, nil
	}

	c.mu.Lock()
	// Re-check under lock.
	now := c.manager.now()
	c.applyEligiblePurgeLocked(key, now)
	if entry, ok := c.items[key]; ok && !c.isExpiredLocked(entry, now) {
		entry.lastAccess = now
		c.lru.MoveToFront(entry.elem)
		val, neg := entry.value, entry.negative
		c.mu.Unlock()
		return val, !neg, nil
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		call.wg.Wait()
		return call.val, call.found, call.err
	}

	call := &inflightCall[V]{}
	call.wg.Add(1)
	c.inflight[key] = call
	c.mu.Unlock()

	val, found, err := loader(ctx)
	call.val, call.found, call.err = val, found, err

	c.mu.Lock()
	delete(c.inflight, key)
	c.mu.Unlock()

	if err == nil {
		if found {
			c.Set(key, val)
		} else {
			c.SetNegative(key)
		}
	}
	call.wg.Done()
	return val, found, err
}

// Purge requests invalidation of key obeying the manager's current purge mode
// when AllowDelayedPurge is true. If AllowDelayedPurge is false, Purge always
// executes immediately as a hard purge.
func (c *Cache[K, V]) Purge(key K) {
	if !c.opts.AllowDelayedPurge {
		c.HardPurge(key)
		return
	}
	delay := c.manager.purgeDelay()
	if delay <= 0 {
		c.HardPurge(key)
		return
	}
	purgeAfter := c.manager.now().Add(delay)
	c.mu.Lock()
	defer c.mu.Unlock()
	// Retain the earliest purge_after so continued writes cannot postpone invalidation indefinitely.
	if existing, ok := c.pendingPurges[key]; !ok || purgeAfter.Before(existing) {
		c.pendingPurges[key] = purgeAfter
	}
}

// HardPurge immediately removes key regardless of the manager's active purge mode.
func (c *Cache[K, V]) HardPurge(key K) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.pendingPurges, key)
	if entry, ok := c.items[key]; ok {
		c.removeLocked(entry)
	}
}

// PurgeAllHard immediately clears every entry in this cache.
func (c *Cache[K, V]) PurgeAllHard() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.items)
	clear(c.pendingPurges)
	c.lru.Init()
}

// Cleanup removes expired entries and executes all eligible delayed purges at now.
func (c *Cache[K, V]) Cleanup(now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	removed := 0
	for k, after := range c.pendingPurges {
		if !now.Before(after) {
			delete(c.pendingPurges, k)
			if entry, ok := c.items[k]; ok {
				c.removeLocked(entry)
				removed++
			}
		}
	}
	for _, entry := range c.items {
		if c.isExpiredLocked(entry, now) {
			c.removeLocked(entry)
			removed++
		}
	}
	return removed
}

func (c *Cache[K, V]) applyEligiblePurgeLocked(key K, now time.Time) {
	if after, ok := c.pendingPurges[key]; ok && !now.Before(after) {
		delete(c.pendingPurges, key)
		if entry, exists := c.items[key]; exists {
			c.removeLocked(entry)
		}
	}
}

func (c *Cache[K, V]) isExpiredLocked(entry *cacheEntry[K, V], now time.Time) bool {
	if entry.negative {
		return now.Sub(entry.loadedAt) >= c.opts.NegativeTTL
	}
	if now.Sub(entry.loadedAt) >= c.opts.AbsoluteTTL {
		return true
	}
	if now.Sub(entry.lastAccess) >= c.opts.IdleTTL {
		return true
	}
	return false
}

func (c *Cache[K, V]) removeLocked(entry *cacheEntry[K, V]) {
	delete(c.items, entry.key)
	c.lru.Remove(entry.elem)
}
