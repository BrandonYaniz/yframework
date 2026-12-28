// Package component defines the passive component contract, stable component
// identity, and narrow typed subsystem registrar boundaries for yFramework.
//
// Components are declarative, database-free registrants in v1. Cross-component
// dependencies are supplied explicitly by the application as typed Go interfaces,
// never through a runtime service locator.
package component

import (
	"context"
	"fmt"
	"strings"

	"github.com/BrandonYaniz/yframework/action"
	"github.com/BrandonYaniz/yframework/authorization"
	"github.com/BrandonYaniz/yframework/config/settings"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/events"
	"github.com/BrandonYaniz/yframework/hooks"
	"github.com/BrandonYaniz/yframework/migrations"
	"github.com/BrandonYaniz/yframework/transaction"
	"github.com/BrandonYaniz/yframework/validation"
	"github.com/BrandonYaniz/yframework/widget"
)

// ID is a permanent, stable component identifier (e.g. "articles", "comments").
type ID string

// String returns the raw identifier string.
func (id ID) String() string { return string(id) }

// Descriptor declares a component's immutable identity, version, and explicit dependencies.
type Descriptor struct {
	ID           ID
	Version      string
	Dependencies []ID
	Description  string
}

// Validate checks static Descriptor invariants.
func (d Descriptor) Validate() error {
	v := validation.New()
	v.Required("component.id", string(d.ID))
	if d.ID != "" {
		v.Identifier("component.id", string(d.ID))
	}
	v.Required("component.version", d.Version)
	seen := make(map[ID]struct{}, len(d.Dependencies))
	for i, dep := range d.Dependencies {
		field := fmt.Sprintf("component.dependencies[%d]", i)
		if strings.TrimSpace(string(dep)) == "" {
			v.Add(field, "required", "dependency ID must not be empty")
			continue
		}
		v.Identifier(field, string(dep))
		if dep == d.ID {
			v.Add(field, "self_dependency", "component cannot depend on itself")
		}
		if _, dup := seen[dep]; dup {
			v.Add(field, "duplicate_dependency", fmt.Sprintf("duplicate dependency %q", dep))
		}
		seen[dep] = struct{}{}
	}
	return v.ErrWithCode(yerrors.CodeComposition, "invalid component descriptor")
}

// MigrationRegistrar is the component-scoped migration registration contract.
type MigrationRegistrar interface {
	Register(name, description, source string, opts ...MigrationOption) error
}

// MigrationOption customizes a component migration registration.
type MigrationOption func(*migrations.Definition)

// WithStatements attaches multi-statement SQL to a component migration.
func WithStatements(stmts ...string) MigrationOption {
	return func(d *migrations.Definition) {
		d.Statements = append([]string(nil), stmts...)
	}
}

// WithUp attaches a custom Go migration callback while keeping source as the canonical checksum artifact.
func WithUp(fn func(ctx context.Context, exec transaction.Executor) error) MigrationOption {
	return func(d *migrations.Definition) {
		d.Up = fn
	}
}

// WithVerify attaches a post-DDL verification callback to a component migration.
func WithVerify(fn func(ctx context.Context, exec transaction.Executor) error) MigrationOption {
	return func(d *migrations.Definition) {
		d.Verify = fn
	}
}

// PermissionRegistrar registers component-owned permissions.
type PermissionRegistrar interface {
	Register(name authorization.Permission, description string, allowForApplications bool) error
}

// WidgetRegistrar registers display-only component-owned widget definitions.
type WidgetRegistrar interface {
	Register(def widget.Definition) error
}

// EventRegistrar is the component-scoped synchronous event subscription contract.
type EventRegistrar interface {
	Subscribe(eventName string, handler events.Handler) error
}

// HookRegistrar is the component-scoped synchronous hook registration contract.
type HookRegistrar interface {
	Register(point hooks.Point, fn hooks.Func) error
}

// Registrar is the composed, strictly typed subsystem registrar passed to
// Component.Register during application composition.
//
// It intentionally exposes no generic RegisterService or Get(name) lookup.
type Registrar interface {
	ComponentID() ID
	Migrations() MigrationRegistrar
	Permissions() PermissionRegistrar
	Actions() *action.Registry
	Widgets() WidgetRegistrar
	Settings() *settings.SettingRegistry
	Events() EventRegistrar
	Hooks() HookRegistrar
}

// Component is the passive v1 component contract.
type Component interface {
	Descriptor() Descriptor
	Register(r Registrar) error
}
