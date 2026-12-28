// Package migrations implements deterministic, checksum-verified, forward-only
// MariaDB migrations owned by framework, application, and components.
package migrations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/transaction"
)

// OwnerType classifies who owns a registered migration.
type OwnerType string

const (
	OwnerFramework   OwnerType = "framework"
	OwnerApplication OwnerType = "application"
	OwnerComponent   OwnerType = "component"
)

// Identity is the durable immutable key for an applied migration.
type Identity struct {
	OwnerType OwnerType `json:"owner_type"`
	OwnerName string    `json:"owner_name"`
	Name      string    `json:"migration_name"`
}

// String formats Identity deterministically as "owner_type:owner_name:migration_name".
func (id Identity) String() string {
	return fmt.Sprintf("%s:%s:%s", id.OwnerType, id.OwnerName, id.Name)
}

// Definition describes an immutable compiled migration.
//
// Either Statements/Source SQL or a custom Up callback (or both, where Source
// provides the canonical checksum artifact) must be provided.
type Definition struct {
	OwnerType   OwnerType
	OwnerName   string
	Name        string
	Description string
	Source      string
	Statements  []string
	Up          func(ctx context.Context, exec transaction.Executor) error
	Verify      func(ctx context.Context, exec transaction.Executor) error
}

// Identity returns the durable identity tuple of this definition.
func (d Definition) Identity() Identity {
	return Identity{
		OwnerType: d.OwnerType,
		OwnerName: d.OwnerName,
		Name:      d.Name,
	}
}

// Checksum returns the canonical 64-character lowercase hex SHA-256 digest of the
// migration source artifact.
func (d Definition) Checksum() string {
	h := sha256.New()
	h.Write([]byte(d.OwnerType))
	h.Write([]byte{0})
	h.Write([]byte(d.OwnerName))
	h.Write([]byte{0})
	h.Write([]byte(d.Name))
	h.Write([]byte{0})
	if d.Source != "" {
		h.Write([]byte(d.Source))
	} else {
		for _, stmt := range d.Statements {
			h.Write([]byte(strings.TrimSpace(stmt)))
			h.Write([]byte{0})
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Validate checks static invariants on a migration definition before registration.
func (d Definition) Validate() error {
	switch d.OwnerType {
	case OwnerFramework, OwnerApplication, OwnerComponent:
	default:
		return yerrors.New(yerrors.CodeMigration, fmt.Sprintf("invalid migration owner_type %q", d.OwnerType))
	}
	if strings.TrimSpace(d.OwnerName) == "" {
		return yerrors.New(yerrors.CodeMigration, "migration owner_name is required")
	}
	if strings.TrimSpace(d.Name) == "" {
		return yerrors.New(yerrors.CodeMigration, "migration name is required")
	}
	if d.Up == nil && strings.TrimSpace(d.Source) == "" && len(d.Statements) == 0 {
		return yerrors.New(yerrors.CodeMigration, fmt.Sprintf("migration %s has no executable SQL or Up callback", d.Identity()))
	}
	if d.Up != nil && strings.TrimSpace(d.Source) == "" && len(d.Statements) == 0 {
		return yerrors.New(yerrors.CodeMigration, fmt.Sprintf("migration %s with custom Up callback must provide a canonical Source string for checksum verification", d.Identity()))
	}
	return nil
}

func (d Definition) clone() Definition {
	cp := d
	if len(d.Statements) > 0 {
		cp.Statements = make([]string, len(d.Statements))
		copy(cp.Statements, d.Statements)
	}
	return cp
}

// Registry stores declarative, DB-free migration definitions in declaration order.
type Registry struct {
	mu     sync.RWMutex
	frozen bool
	seen   map[Identity]struct{}
	defs   []Definition
}

// NewRegistry creates a new empty migration Registry.
func NewRegistry() *Registry {
	return &Registry{
		seen: make(map[Identity]struct{}),
	}
}

// Register adds an immutable migration definition, rejecting duplicates or late registration after Freeze.
func (r *Registry) Register(def Definition) error {
	if err := def.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return yerrors.New(yerrors.CodeFrozen, "cannot register migration after registry is frozen")
	}
	id := def.Identity()
	if _, exists := r.seen[id]; exists {
		return yerrors.New(yerrors.CodeConflict, fmt.Sprintf("duplicate migration %s", id))
	}
	r.seen[id] = struct{}{}
	r.defs = append(r.defs, def.clone())
	return nil
}

// Freeze prevents any further registrations.
func (r *Registry) Freeze() {
	r.mu.Lock()
	r.frozen = true
	r.mu.Unlock()
}

// IsFrozen reports whether the registry has been frozen.
func (r *Registry) IsFrozen() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.frozen
}

// Ordered returns immutable copies of all registered migrations in canonical execution order:
//  1. framework migrations (in declared order)
//  2. application migrations (in declared order)
//  3. component migrations grouped by componentOrder (in declared order within each component)
//
// If any registered component owner is absent from componentOrder, an error is returned.
func (r *Registry) Ordered(componentOrder []string) ([]Definition, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var frameworkDefs []Definition
	var appDefs []Definition
	compByOwner := make(map[string][]Definition)

	for _, d := range r.defs {
		switch d.OwnerType {
		case OwnerFramework:
			frameworkDefs = append(frameworkDefs, d.clone())
		case OwnerApplication:
			appDefs = append(appDefs, d.clone())
		case OwnerComponent:
			compByOwner[d.OwnerName] = append(compByOwner[d.OwnerName], d.clone())
		}
	}

	out := make([]Definition, 0, len(r.defs))
	out = append(out, frameworkDefs...)
	out = append(out, appDefs...)

	used := make(map[string]bool, len(componentOrder))
	for _, comp := range componentOrder {
		if defs, ok := compByOwner[comp]; ok {
			out = append(out, defs...)
			used[comp] = true
		}
	}

	for owner := range compByOwner {
		if !used[owner] {
			return nil, yerrors.New(yerrors.CodeComposition, fmt.Sprintf("component %q has registered migrations but is missing from resolved component dependency order", owner))
		}
	}

	return out, nil
}
