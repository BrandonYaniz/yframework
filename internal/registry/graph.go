package registry

import (
	"fmt"
	"sort"
	"strings"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// DependencyGraph validates component dependencies and resolves a strictly
// deterministic topological initialization order (dependencies before dependents).
type DependencyGraph struct {
	nodes map[string][]string
}

// NewDependencyGraph creates an empty DependencyGraph.
func NewDependencyGraph() *DependencyGraph {
	return &DependencyGraph{
		nodes: make(map[string][]string),
	}
}

// AddNode registers id with its declared dependencies.
func (g *DependencyGraph) AddNode(id string, deps []string) error {
	if id == "" {
		return yerrors.New(yerrors.CodeComposition, "dependency graph node ID must not be empty")
	}
	if _, exists := g.nodes[id]; exists {
		return yerrors.New(yerrors.CodeConflict, fmt.Sprintf("duplicate component %q in dependency graph", id))
	}
	// Deduplicate and sort dependencies for strict determinism.
	seen := make(map[string]struct{}, len(deps))
	clean := make([]string, 0, len(deps))
	for _, dep := range deps {
		if dep == id {
			return yerrors.New(yerrors.CodeComposition, fmt.Sprintf("component %q cannot depend on itself", id))
		}
		if _, dup := seen[dep]; dup {
			continue
		}
		seen[dep] = struct{}{}
		clean = append(clean, dep)
	}
	sort.Strings(clean)
	g.nodes[id] = clean
	return nil
}

// Resolve validates that all declared dependencies exist and contain no cycles,
// returning a deterministic topological order where every dependency appears
// before all nodes that depend on it.
func (g *DependencyGraph) Resolve() ([]string, error) {
	keys := make([]string, 0, len(g.nodes))
	for k := range g.nodes {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	// Validate missing dependencies in deterministic key order.
	for _, id := range keys {
		for _, dep := range g.nodes[id] {
			if _, ok := g.nodes[dep]; !ok {
				return nil, yerrors.New(yerrors.CodeComposition, fmt.Sprintf("component %q depends on unregistered component %q", id, dep))
			}
		}
	}

	const (
		stateUnvisited = 0
		stateVisiting  = 1
		stateVisited   = 2
	)
	state := make(map[string]int, len(g.nodes))
	order := make([]string, 0, len(g.nodes))
	stack := make([]string, 0, len(g.nodes))

	var dfs func(id string) error
	dfs = func(id string) error {
		state[id] = stateVisiting
		stack = append(stack, id)
		for _, dep := range g.nodes[id] {
			switch state[dep] {
			case stateVisiting:
				// Build readable cycle path.
				start := 0
				for i, s := range stack {
					if s == dep {
						start = i
						break
					}
				}
				cycle := append(append([]string{}, stack[start:]...), dep)
				return yerrors.New(yerrors.CodeComposition, fmt.Sprintf("component dependency cycle detected: %s", strings.Join(cycle, " -> ")))
			case stateUnvisited:
				if err := dfs(dep); err != nil {
					return err
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = stateVisited
		order = append(order, id)
		return nil
	}

	for _, id := range keys {
		if state[id] == stateUnvisited {
			if err := dfs(id); err != nil {
				return nil, err
			}
		}
	}

	return order, nil
}
