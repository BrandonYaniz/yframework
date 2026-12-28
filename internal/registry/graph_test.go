package registry

import (
	"reflect"
	"sync"
	"testing"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

func TestFrozenMapDeterminismCopiesAndConcurrency(t *testing.T) {
	type item struct {
		Name string
		Tags []string
	}
	clone := func(in item) item {
		cp := in
		cp.Tags = append([]string(nil), in.Tags...)
		return cp
	}

	m := NewFrozenMap(clone)
	if err := m.Register("zeta", item{Name: "zeta", Tags: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	if err := m.Register("alpha", item{Name: "alpha", Tags: []string{"b"}}); err != nil {
		t.Fatal(err)
	}
	if err := m.Register("alpha", item{Name: "dup"}); !yerrors.IsCode(err, yerrors.CodeConflict) {
		t.Fatalf("expected CodeConflict on duplicate key, got %v", err)
	}

	m.Freeze()
	if err := m.Register("late", item{Name: "late"}); !yerrors.IsCode(err, yerrors.CodeFrozen) {
		t.Fatalf("expected CodeFrozen after Freeze, got %v", err)
	}

	if got := m.Keys(); !reflect.DeepEqual(got, []string{"alpha", "zeta"}) {
		t.Fatalf("Keys() = %v, want [alpha zeta]", got)
	}

	// Mutating retrieved copy must not mutate internal registry state.
	v, ok := m.Get("alpha")
	if !ok {
		t.Fatalf("expected alpha")
	}
	v.Tags[0] = "MUTATED"
	v2, _ := m.Get("alpha")
	if v2.Tags[0] != "b" {
		t.Fatalf("FrozenMap did not isolate copies")
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = m.Keys()
				_ = m.Snapshot()
				_, _ = m.Get("zeta")
			}
		}()
	}
	wg.Wait()
}

func TestDependencyGraphChainDiamondDeterminismAndErrors(t *testing.T) {
	// Chain + diamond + independent nodes must always resolve deterministically across trials.
	var baseline []string
	for trial := 0; trial < 20; trial++ {
		g := NewDependencyGraph()
		_ = g.AddNode("c", []string{"b"})
		_ = g.AddNode("b", []string{"a"})
		_ = g.AddNode("a", nil)
		_ = g.AddNode("d", []string{"b", "e"})
		_ = g.AddNode("e", []string{"a"})
		_ = g.AddNode("solo", nil)

		order, err := g.Resolve()
		if err != nil {
			t.Fatalf("Resolve failed: %v", err)
		}
		if trial == 0 {
			baseline = order
		} else if !reflect.DeepEqual(order, baseline) {
			t.Fatalf("nondeterministic order on trial %d: got %v, want %v", trial, order, baseline)
		}

		// Verify every dependency appears before its dependent.
		pos := make(map[string]int, len(order))
		for i, id := range order {
			pos[id] = i
		}
		if !(pos["a"] < pos["b"] && pos["b"] < pos["c"] && pos["a"] < pos["e"] && pos["b"] < pos["d"] && pos["e"] < pos["d"]) {
			t.Fatalf("invalid topological order: %v", order)
		}
	}

	// Missing dependency.
	gMissing := NewDependencyGraph()
	_ = gMissing.AddNode("comments", []string{"articles"})
	if _, err := gMissing.Resolve(); !yerrors.IsCode(err, yerrors.CodeComposition) {
		t.Fatalf("expected CodeComposition for missing dependency, got %v", err)
	}

	// Cycle detection.
	gCycle := NewDependencyGraph()
	_ = gCycle.AddNode("a", []string{"b"})
	_ = gCycle.AddNode("b", []string{"c"})
	_ = gCycle.AddNode("c", []string{"a"})
	if _, err := gCycle.Resolve(); !yerrors.IsCode(err, yerrors.CodeComposition) {
		t.Fatalf("expected CodeComposition for dependency cycle, got %v", err)
	}

	// Self-dependency.
	gSelf := NewDependencyGraph()
	if err := gSelf.AddNode("self", []string{"self"}); !yerrors.IsCode(err, yerrors.CodeComposition) {
		t.Fatalf("expected CodeComposition for self-dependency, got %v", err)
	}
}
