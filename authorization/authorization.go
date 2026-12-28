// Package authorization implements deny-by-default permission registration,
// flat roles, additive direct user grants, delegated client/installation
// capability intersection, revision-based cache invalidation, and typed
// component-owned resource authorization contracts.
package authorization

import (
	"context"
	"fmt"
	"strings"

	"github.com/BrandonYaniz/yframework/auth"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/registry"
	"github.com/BrandonYaniz/yframework/validation"
)

// Permission is a stable, component-qualified permission name (e.g. "article.read").
type Permission string

func (p Permission) String() string { return string(p) }

// AccessPolicy defines which authentication identities must be present on a route or operation.
type AccessPolicy string

const (
	PolicyPublic             AccessPolicy = "public"
	PolicyUser               AccessPolicy = "user"
	PolicyApplication        AccessPolicy = "application"
	PolicyApplicationAndUser AccessPolicy = "application_and_user"
)

// Validate checks whether policy is a recognized v1 AccessPolicy.
func (p AccessPolicy) Validate() error {
	switch p {
	case PolicyPublic, PolicyUser, PolicyApplication, PolicyApplicationAndUser:
		return nil
	default:
		return yerrors.New(yerrors.CodeInvalidInput, fmt.Sprintf("invalid access policy %q", p))
	}
}

// PermissionDefinition describes a registered permission in compiled code.
// AllowForApplications must be explicitly true only for read/query or narrow
// ingestion permissions; ordinary write permissions cannot be delegated to
// application tokens.
type PermissionDefinition struct {
	Name                 Permission
	Owner                string
	Description          string
	AllowForApplications bool
}

// Registry holds compiled permission definitions, frozen prior to database startup.
type Registry struct {
	entries *registry.FrozenMap[PermissionDefinition]
}

// NewRegistry constructs an empty permission Registry.
func NewRegistry() *Registry {
	return &Registry{
		entries: registry.NewFrozenMap[PermissionDefinition](nil),
	}
}

// Register adds a stable permission definition before Freeze.
func (r *Registry) Register(def PermissionDefinition) error {
	v := validation.New()
	v.Required("permission.name", string(def.Name))
	if def.Name != "" {
		v.Identifier("permission.name", string(def.Name))
	}
	v.Required("permission.owner", def.Owner)
	if err := v.ErrWithCode(yerrors.CodeComposition, "invalid permission definition"); err != nil {
		return err
	}
	return r.entries.Register(string(def.Name), def)
}

// Get looks up a registered permission definition.
func (r *Registry) Get(name Permission) (PermissionDefinition, bool) {
	return r.entries.Get(string(name))
}

// Exists reports whether name is a registered permission.
func (r *Registry) Exists(name Permission) bool {
	_, ok := r.entries.Get(string(name))
	return ok
}

// All returns all registered permission definitions in deterministic sorted order.
func (r *Registry) All() []PermissionDefinition {
	return r.entries.Snapshot()
}

// Freeze prevents further permission registrations.
func (r *Registry) Freeze() { r.entries.Freeze() }

// IsFrozen reports whether the permission registry is frozen.
func (r *Registry) IsFrozen() bool { return r.entries.IsFrozen() }

// ResourceAuthorizer is the typed, component-owned resource authorization hook
// for ownership, visibility, state, and domain-specific ABAC/ReBAC checks.
type ResourceAuthorizer[R any] interface {
	Authorize(ctx context.Context, actor *auth.RequestIdentity, resource R) error
}

// ResourceAuthorizerFunc adapts a plain function into a ResourceAuthorizer[R].
type ResourceAuthorizerFunc[R any] func(ctx context.Context, actor *auth.RequestIdentity, resource R) error

func (f ResourceAuthorizerFunc[R]) Authorize(ctx context.Context, actor *auth.RequestIdentity, resource R) error {
	return f(ctx, actor, resource)
}

// PermissionSet is an immutable set of resolved effective permissions.
type PermissionSet map[Permission]struct{}

// Has reports whether the set contains p.
func (s PermissionSet) Has(p Permission) bool {
	if len(s) == 0 {
		return false
	}
	_, ok := s[p]
	return ok
}

// HasAll reports whether the set contains every permission in required.
func (s PermissionSet) HasAll(required ...Permission) bool {
	for _, p := range required {
		if !s.Has(p) {
			return false
		}
	}
	return true
}

// Intersect returns a new PermissionSet containing only permissions present in both s and other.
func (s PermissionSet) Intersect(other PermissionSet) PermissionSet {
	out := make(PermissionSet)
	for p := range s {
		if other.Has(p) {
			out[p] = struct{}{}
		}
	}
	return out
}

func validateName(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return yerrors.New(yerrors.CodeInvalidInput, field+" is required")
	}
	return nil
}
