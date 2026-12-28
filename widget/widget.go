package widget

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"sort"
	"strings"
	"sync/atomic"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/registry"
	"github.com/BrandonYaniz/yframework/render"
	"github.com/BrandonYaniz/yframework/validation"
)

// RuleMode specifies whether a placement filter includes or excludes a target.
// Explicit exclusions always win over includes.
type RuleMode string

const (
	RuleInclude RuleMode = "include"
	RuleExclude RuleMode = "exclude"
)

// Definition is a compiled, display-only widget type registered by a component.
// Widgets never own POST processing or authoritative domain writes.
type Definition struct {
	Name           string
	Owner          string
	Description    string
	Assets         []render.Asset
	ValidateConfig func(rawJSON []byte) error
	Render         func(ctx context.Context, rawJSON []byte) (template.HTML, error)
}

// Registry stores frozen compiled widget definitions.
type Registry struct {
	entries *registry.FrozenMap[Definition]
}

// NewRegistry creates a new widget Registry.
func NewRegistry() *Registry {
	return &Registry{
		entries: registry.NewFrozenMap[Definition](nil),
	}
}

// Register adds a compiled widget definition prior to Freeze.
func (r *Registry) Register(def Definition) error {
	v := validation.New()
	v.Required("widget.name", def.Name)
	if def.Name != "" {
		v.Identifier("widget.name", def.Name)
	}
	v.Required("widget.owner", def.Owner)
	if def.Render == nil {
		v.Add("widget.render", "required", "widget Render callback is required")
	}
	if err := v.ErrWithCode(yerrors.CodeComposition, "invalid widget definition"); err != nil {
		return err
	}
	return r.entries.Register(def.Name, def)
}

func (r *Registry) Get(name string) (Definition, bool) { return r.entries.Get(name) }
func (r *Registry) Freeze()                            { r.entries.Freeze() }
func (r *Registry) IsFrozen() bool                     { return r.entries.IsFrozen() }

// Instance describes a configured widget instance (typically loaded from MariaDB).
type Instance struct {
	WidgetID     string
	WidgetName   string
	InstanceName string
	ConfigJSON   string
	Enabled      bool
}

// RouteRule filters a placement by route (and optionally its descendants).
type RouteRule struct {
	RouteID            string
	Mode               RuleMode
	IncludeDescendants bool
}

// ActionRule filters a placement by action name and/or action kind.
type ActionRule struct {
	ActionName string
	ActionKind string
	Mode       RuleMode
}

// HandlerRule filters a placement by exact route handler ID.
type HandlerRule struct {
	HandlerID string
	Mode      RuleMode
}

// Placement binds a widget instance into a named area with position and filter rules.
type Placement struct {
	PlacementID  string
	AreaName     string
	InstanceName string
	Position     int
	Enabled      bool
	RouteRules   []RouteRule
	ActionRules  []ActionRule
	HandlerRules []HandlerRule
}

// Snapshot holds validated, immutable widget instances and pre-indexed placements.
type Snapshot struct {
	registry    *Registry
	instances   map[string]Instance
	byArea      map[string][]Placement
	maxDepth    int
	maxPerReq   int
}

// Compile validates widget instances and placements against the frozen widget Registry,
// returning an immutable Snapshot. Invalid configuration rejects the entire candidate snapshot.
func Compile(reg *Registry, areas []string, instances []Instance, placements []Placement) (*Snapshot, error) {
	if reg == nil {
		return nil, yerrors.New(yerrors.CodeComposition, "widget registry is required")
	}
	areaSet := make(map[string]bool, len(areas))
	for _, a := range areas {
		areaSet[a] = true
	}

	instMap := make(map[string]Instance, len(instances))
	for _, inst := range instances {
		if !inst.Enabled {
			continue
		}
		def, ok := reg.Get(inst.WidgetName)
		if !ok {
			return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("widget instance %q references unknown widget %q", inst.InstanceName, inst.WidgetName))
		}
		if inst.ConfigJSON != "" && !json.Valid([]byte(inst.ConfigJSON)) {
			return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("widget instance %q has invalid configuration_json", inst.InstanceName))
		}
		if def.ValidateConfig != nil {
			if err := def.ValidateConfig([]byte(inst.ConfigJSON)); err != nil {
				return nil, yerrors.Wrap(err, yerrors.CodeConfigInvalid, fmt.Sprintf("widget instance %q config validation failed", inst.InstanceName))
			}
		}
		instMap[inst.InstanceName] = inst
	}

	byArea := make(map[string][]Placement)
	for _, p := range placements {
		if !p.Enabled {
			continue
		}
		if !areaSet[p.AreaName] {
			return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("widget placement %q references unknown area %q", p.PlacementID, p.AreaName))
		}
		if _, ok := instMap[p.InstanceName]; !ok {
			return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("widget placement %q references unknown/disabled instance %q", p.PlacementID, p.InstanceName))
		}
		byArea[p.AreaName] = append(byArea[p.AreaName], p)
	}

	// Deterministic sort per area by (Position ASC, PlacementID ASC).
	for area := range byArea {
		sort.Slice(byArea[area], func(i, j int) bool {
			if byArea[area][i].Position != byArea[area][j].Position {
				return byArea[area][i].Position < byArea[area][j].Position
			}
			return byArea[area][i].PlacementID < byArea[area][j].PlacementID
		})
	}

	return &Snapshot{
		registry:  reg,
		instances: instMap,
		byArea:    byArea,
		maxDepth:  4,
		maxPerReq: 32,
	}, nil
}

// ResolveArea evaluates include/exclude filters (exclusions win) and returns the
// ordered widget instances eligible for areaName on the given route/handler/action context.
func (s *Snapshot) ResolveArea(areaName, routeID string, ancestors []string, handlerID, actionName, actionKind string) []Instance {
	if s == nil {
		return nil
	}
	candidates := s.byArea[areaName]
	if len(candidates) == 0 {
		return nil
	}
	ancestorSet := make(map[string]bool, len(ancestors))
	for _, a := range ancestors {
		ancestorSet[a] = true
	}

	var resolved []Instance
	for _, p := range candidates {
		if matchesPlacement(p, routeID, ancestorSet, handlerID, actionName, actionKind) {
			resolved = append(resolved, s.instances[p.InstanceName])
		}
	}
	return resolved
}

func matchesPlacement(p Placement, routeID string, ancestors map[string]bool, handlerID, actionName, actionKind string) bool {
	hasInclude := false
	matchedInclude := false

	// 1. Route rules (exclusions win; parent inheritance additive via include_descendants).
	for _, rr := range p.RouteRules {
		hit := rr.RouteID == routeID || (rr.IncludeDescendants && ancestors[rr.RouteID])
		if rr.Mode == RuleExclude && hit {
			return false
		}
		if rr.Mode == RuleInclude {
			hasInclude = true
			if hit {
				matchedInclude = true
			}
		}
	}

	// 2. Handler rules (exclusions win).
	for _, hr := range p.HandlerRules {
		hit := hr.HandlerID == handlerID
		if hr.Mode == RuleExclude && hit {
			return false
		}
		if hr.Mode == RuleInclude {
			hasInclude = true
			if hit {
				matchedInclude = true
			}
		}
	}

	// 3. Action rules (exclusions win).
	for _, ar := range p.ActionRules {
		hit := (ar.ActionName != "" && ar.ActionName == actionName) || (ar.ActionKind != "" && ar.ActionKind == actionKind)
		if ar.Mode == RuleExclude && hit {
			return false
		}
		if ar.Mode == RuleInclude {
			hasInclude = true
			if hit {
				matchedInclude = true
			}
		}
	}

	if hasInclude && !matchedInclude {
		return false
	}
	return true
}

// RenderArea implements server.WidgetAreaRenderer, rendering resolved placements
// for areaName while deduplicating required assets into assets.
func (s *Snapshot) RenderArea(ctx context.Context, areaName, routeID string, ancestors []string, handlerID, actionName, actionKind string, assets *render.AssetSet) (template.HTML, error) {
	instances := s.ResolveArea(areaName, routeID, ancestors, handlerID, actionName, actionKind)
	var b strings.Builder
	for i, inst := range instances {
		if i >= s.maxPerReq {
			break
		}
		html, err := s.RenderInstance(ctx, inst.InstanceName, assets)
		if err != nil {
			return "", err
		}
		b.WriteString(string(html))
	}
	return template.HTML(b.String()), nil
}

// RenderInstance renders a single named widget instance and registers its assets.
func (s *Snapshot) RenderInstance(ctx context.Context, instanceName string, assets *render.AssetSet) (template.HTML, error) {
	if s == nil {
		return "", nil
	}
	inst, ok := s.instances[instanceName]
	if !ok {
		return "", yerrors.New(yerrors.CodeNotFound, fmt.Sprintf("widget instance %q not found", instanceName))
	}
	def, ok := s.registry.Get(inst.WidgetName)
	if !ok {
		return "", yerrors.New(yerrors.CodeInternal, fmt.Sprintf("widget definition %q not found", inst.WidgetName))
	}
	if assets != nil {
		for _, a := range def.Assets {
			if err := assets.Add(a); err != nil {
				return "", err
			}
		}
	}
	return def.Render(ctx, []byte(inst.ConfigJSON))
}

// SnapshotHolder atomically swaps validated widget snapshots.
type SnapshotHolder struct {
	ptr atomic.Pointer[Snapshot]
}

func (h *SnapshotHolder) Swap(s *Snapshot) {
	if s != nil {
		h.ptr.Store(s)
	}
}

func (h *SnapshotHolder) Current() *Snapshot { return h.ptr.Load() }

// RenderArea delegates to the currently active atomic Snapshot.
func (h *SnapshotHolder) RenderArea(ctx context.Context, areaName, routeID string, ancestors []string, handlerID, actionName, actionKind string, assets *render.AssetSet) (template.HTML, error) {
	cur := h.Current()
	if cur == nil {
		return "", nil
	}
	return cur.RenderArea(ctx, areaName, routeID, ancestors, handlerID, actionName, actionKind, assets)
}

// RenderInstance delegates to the currently active atomic Snapshot.
func (h *SnapshotHolder) RenderInstance(ctx context.Context, instanceName string, assets *render.AssetSet) (template.HTML, error) {
	cur := h.Current()
	if cur == nil {
		return "", nil
	}
	return cur.RenderInstance(ctx, instanceName, assets)
}
