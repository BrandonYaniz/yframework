package cache

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCachePurgeModesAndHardPurge(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	mgr, err := NewManager(ManagerOptions{
		InitialMode:     PurgeModeReduced,
		ReducedPurgeTTL: 30 * time.Second,
		HoldPurgeTTL:    5 * time.Minute,
		Now:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Delayed-purge-eligible cache (e.g. content metadata).
	contentCache, err := NewCache[string, string](mgr, Options{
		Name:              "articles",
		MaxEntries:        10,
		IdleTTL:           10 * time.Minute,
		AbsoluteTTL:       30 * time.Minute,
		AllowDelayedPurge: true,
	})
	if err != nil {
		t.Fatalf("NewCache(articles): %v", err)
	}

	// Security-sensitive cache: AllowDelayedPurge=false -> always hard-purges immediately!
	authCache, err := NewCache[string, string](mgr, Options{
		Name:              "authz",
		MaxEntries:        10,
		IdleTTL:           10 * time.Minute,
		AbsoluteTTL:       30 * time.Minute,
		AllowDelayedPurge: false,
	})
	if err != nil {
		t.Fatalf("NewCache(authz): %v", err)
	}

	contentCache.Set("a1", "v1")
	authCache.Set("u1", "allow")

	// Ordinary purge in Reduced mode: contentCache waits 30s; authCache purges immediately!
	contentCache.Purge("a1")
	authCache.Purge("u1")

	if _, hit, _ := authCache.Get("u1"); hit {
		t.Fatalf("security-sensitive cache failed to hard-purge immediately in Reduced mode")
	}
	if _, hit, _ := contentCache.Get("a1"); !hit {
		t.Fatalf("delayed-purge cache purged before reduced TTL elapsed")
	}

	// Repeated purge in Hold mode must NOT postpone the earlier purge_after timestamp.
	if err := mgr.SetMode(PurgeModeHold); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Second)
	contentCache.Purge("a1")

	// At t+30s (original purge_after), entry MUST be purged despite Hold mode.
	now = now.Add(20 * time.Second)
	if _, hit, _ := contentCache.Get("a1"); hit {
		t.Fatalf("earliest purge_after was wrongly postponed by subsequent Purge in Hold mode")
	}

	// HardPurge bypasses Hold mode immediately.
	contentCache.Set("a2", "v2")
	contentCache.HardPurge("a2")
	if _, hit, _ := contentCache.Get("a2"); hit {
		t.Fatalf("HardPurge did not bypass Hold mode")
	}
}

func TestCacheSingleflightAndLRU(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	mgr, _ := NewManager(ManagerOptions{
		InitialMode:     PurgeModeNormal,
		ReducedPurgeTTL: 10 * time.Second,
		HoldPurgeTTL:    60 * time.Second,
		Now:             func() time.Time { return now },
	})
	c, _ := NewCache[string, int](mgr, Options{
		Name:        "books",
		MaxEntries:  2,
		IdleTTL:     time.Minute,
		AbsoluteTTL: 5 * time.Minute,
		NegativeTTL: 15 * time.Second,
	})

	var loads atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			val, found, err := c.GetOrLoad(context.Background(), "k1", func(ctx context.Context) (int, bool, error) {
				loads.Add(1)
				time.Sleep(25 * time.Millisecond)
				return 42, true, nil
			})
			if err != nil || !found || val != 42 {
				t.Errorf("GetOrLoad = (%d, %v, %v)", val, found, err)
			}
		}()
	}
	wg.Wait()
	if loads.Load() != 1 {
		t.Fatalf("expected singleflight to suppress concurrent loads to 1, got %d", loads.Load())
	}

	// LRU capacity 2: inserting k2, touching k1, inserting k3 should evict k2.
	c.Set("k2", 2)
	_, _, _ = c.Get("k1")
	c.Set("k3", 3)
	if _, hit, _ := c.Get("k2"); hit {
		t.Fatalf("expected LRU eviction of k2")
	}
	if _, hit, _ := c.Get("k1"); !hit {
		t.Fatalf("expected k1 retained after access")
	}
}
