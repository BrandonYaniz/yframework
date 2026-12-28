// Package application provides validated application composition, deterministic
// component registration, atomic registry freeze, and lifecycle handoff.
//
// Applications own `main` and construct yFramework via application.NewBuilder.
// This package intentionally exposes no runtime service locator or generic
// dependency lookup.
package application

import (
	"context"
	"fmt"
	"sync"

	"github.com/BrandonYaniz/yframework/cache"
	"github.com/BrandonYaniz/yframework/component"
	"github.com/BrandonYaniz/yframework/config"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/events"
	"github.com/BrandonYaniz/yframework/hooks"
	"github.com/BrandonYaniz/yframework/internal/registry"
	"github.com/BrandonYaniz/yframework/logging"
	"github.com/BrandonYaniz/yframework/mariadb"
	"github.com/BrandonYaniz/yframework/migrations"
)

// Builder composes an application's static configuration, migrations, and
// components prior to any database connection or mutation.
type Builder struct {
	mu          sync.Mutex
	built       bool
	cfg         *config.Config
	logger      logging.Logger
	components  *registry.FrozenMap[component.Component]
	descriptors *registry.FrozenMap[component.Descriptor]
	migrations  *migrations.Registry
	events      *events.Bus
	hooks       *hooks.Registry
}

// NewBuilder validates static deployment configuration and initializes a Builder.
func NewBuilder(cfg *config.Config, logger logging.Logger) (*Builder, error) {
	if cfg == nil {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, "deployment configuration is required")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Builder{
		cfg:         cfg,
		logger:      logger,
		components:  registry.NewFrozenMap[component.Component](nil),
		descriptors: registry.NewFrozenMap[component.Descriptor](cloneDescriptor),
		migrations:  migrations.NewRegistry(),
		events:      events.NewBus(logger),
		hooks:       hooks.NewRegistry(),
	}, nil
}

// RegisterFrameworkMigration registers a framework-owned migration prior to Build.
func (b *Builder) RegisterFrameworkMigration(name, description, source string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.built {
		return yerrors.New(yerrors.CodeFrozen, "cannot register migration after application Build")
	}
	return b.migrations.Register(migrations.Definition{
		OwnerType:   migrations.OwnerFramework,
		OwnerName:   "yframework",
		Name:        name,
		Description: description,
		Source:      source,
	})
}

// RegisterApplicationMigration registers an application-owned migration prior to Build.
func (b *Builder) RegisterApplicationMigration(name, description, source string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.built {
		return yerrors.New(yerrors.CodeFrozen, "cannot register migration after application Build")
	}
	return b.migrations.Register(migrations.Definition{
		OwnerType:   migrations.OwnerApplication,
		OwnerName:   b.cfg.Application.Name,
		Name:        name,
		Description: description,
		Source:      source,
	})
}

// RegisterComponent validates and registers a passive component prior to Build.
func (b *Builder) RegisterComponent(c component.Component) error {
	if c == nil {
		return yerrors.New(yerrors.CodeComposition, "component must not be nil")
	}
	desc := c.Descriptor()
	if err := desc.Validate(); err != nil {
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.built {
		return yerrors.New(yerrors.CodeFrozen, fmt.Sprintf("cannot register component %q after application Build", desc.ID))
	}
	if err := b.descriptors.Register(string(desc.ID), desc); err != nil {
		return err
	}
	if err := b.components.Register(string(desc.ID), c); err != nil {
		return err
	}
	return nil
}

// Build validates static config and the component dependency graph, registers
// every component in deterministic topological dependency order, atomically
// freezes all static registries, and returns an immutable Application.
//
// Build performs zero database I/O; any composition failure aborts before
// database connection or mutation.
func (b *Builder) Build() (*Application, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.built {
		return nil, yerrors.New(yerrors.CodeFrozen, "application Builder.Build has already been called")
	}

	// Re-validate static configuration in case caller mutated cfg fields before Build.
	if err := b.cfg.Validate(); err != nil {
		return nil, err
	}

	// Build and validate component dependency graph deterministically.
	graph := registry.NewDependencyGraph()
	for _, desc := range b.descriptors.Snapshot() {
		deps := make([]string, len(desc.Dependencies))
		for i, dep := range desc.Dependencies {
			deps[i] = string(dep)
		}
		if err := graph.AddNode(string(desc.ID), deps); err != nil {
			return nil, err
		}
	}

	order, err := graph.Resolve()
	if err != nil {
		return nil, err
	}

	// Register components strictly in deterministic dependency-first order.
	for _, id := range order {
		comp, ok := b.components.Get(id)
		if !ok {
			return nil, yerrors.New(yerrors.CodeComposition, fmt.Sprintf("component %q missing during registration", id))
		}
		reg := &scopedComponentRegistrar{
			id:         component.ID(id),
			migrations: b.migrations,
			events:     b.events,
			hooks:      b.hooks,
		}
		if err := comp.Register(reg); err != nil {
			return nil, yerrors.Wrap(err, yerrors.CodeComposition, fmt.Sprintf("component %q registration failed", id))
		}
	}

	// Verify all registered migrations order cleanly against the resolved component graph.
	if _, err := b.migrations.Ordered(order); err != nil {
		return nil, err
	}

	cacheMgr, err := cache.NewManager(cache.ManagerOptions{
		InitialMode:     cache.PurgeMode(b.cfg.Cache.InitialPurgeMode),
		ReducedPurgeTTL: b.cfg.Cache.ReducedPurgeTTL.Duration,
		HoldPurgeTTL:    b.cfg.Cache.HoldPurgeTTL.Duration,
	})
	if err != nil {
		return nil, err
	}

	// Freeze all static registries atomically.
	b.components.Freeze()
	b.descriptors.Freeze()
	b.migrations.Freeze()
	b.events.Freeze()
	b.hooks.Freeze()
	b.built = true

	orderCopy := make([]string, len(order))
	copy(orderCopy, order)

	return &Application{
		cfg:            b.cfg,
		logger:         b.logger,
		componentOrder: orderCopy,
		descriptors:    b.descriptors,
		migrations:     b.migrations,
		events:         b.events,
		hooks:          b.hooks,
		cache:          cacheMgr,
	}, nil
}

// Application represents a statically validated, frozen yFramework composition.
// It exposes only narrow lifecycle, migration, and framework coordination boundaries.
type Application struct {
	cfg            *config.Config
	logger         logging.Logger
	componentOrder []string
	descriptors    *registry.FrozenMap[component.Descriptor]
	migrations     *migrations.Registry
	events         *events.Bus
	hooks          *hooks.Registry
	cache          *cache.Manager
}

// Config returns the validated deployment configuration.
func (a *Application) Config() *config.Config {
	return a.cfg
}

// ComponentOrder returns an immutable copy of the resolved topological component order.
func (a *Application) ComponentOrder() []string {
	out := make([]string, len(a.componentOrder))
	copy(out, a.componentOrder)
	return out
}

// ComponentDescriptors returns immutable copies of all registered component descriptors in dependency order.
func (a *Application) ComponentDescriptors() []component.Descriptor {
	out := make([]component.Descriptor, 0, len(a.componentOrder))
	for _, id := range a.componentOrder {
		if desc, ok := a.descriptors.Get(id); ok {
			out = append(out, desc)
		}
	}
	return out
}

// Migrations returns the frozen migration registry.
func (a *Application) Migrations() *migrations.Registry { return a.migrations }

// Events returns the frozen synchronous event bus.
func (a *Application) Events() *events.Bus { return a.events }

// Hooks returns the frozen synchronous hook registry.
func (a *Application) Hooks() *hooks.Registry { return a.hooks }

// Cache returns the central cache manager.
func (a *Application) Cache() *cache.Manager { return a.cache }

// ValidateDatabase opens a startup MariaDB connection and performs non-mutating
// compatibility and migration integrity validation.
func (a *Application) ValidateDatabase(ctx context.Context) (migrations.ValidationReport, error) {
	startupDB, err := mariadb.OpenStartup(ctx, a.cfg.Database)
	if err != nil {
		return migrations.ValidationReport{}, err
	}
	defer startupDB.Close()

	cli := migrations.NewCLIService(startupDB, a.migrations, a.componentOrder, migrations.RunnerOptions{
		Logger: a.logger,
	})
	return cli.Validate(ctx)
}

// Migrate opens a startup MariaDB connection, verifies compatibility, acquires
// the migration advisory lock, applies all pending framework/application/component
// migrations in canonical order, and closes the startup connection.
func (a *Application) Migrate(ctx context.Context) (migrations.RunReport, error) {
	startupDB, err := mariadb.OpenStartup(ctx, a.cfg.Database)
	if err != nil {
		return migrations.RunReport{}, err
	}
	defer startupDB.Close()

	cli := migrations.NewCLIService(startupDB, a.migrations, a.componentOrder, migrations.RunnerOptions{
		Logger: a.logger,
	})
	return cli.Migrate(ctx)
}

type scopedComponentRegistrar struct {
	id         component.ID
	migrations *migrations.Registry
	events     *events.Bus
	hooks      *hooks.Registry
}

func (r *scopedComponentRegistrar) ComponentID() component.ID { return r.id }
func (r *scopedComponentRegistrar) Migrations() component.MigrationRegistrar {
	return scopedMigrationRegistrar{owner: string(r.id), reg: r.migrations}
}
func (r *scopedComponentRegistrar) Events() component.EventRegistrar {
	return scopedEventRegistrar{owner: string(r.id), bus: r.events}
}
func (r *scopedComponentRegistrar) Hooks() component.HookRegistrar {
	return scopedHookRegistrar{owner: string(r.id), reg: r.hooks}
}

type scopedMigrationRegistrar struct {
	owner string
	reg   *migrations.Registry
}

func (m scopedMigrationRegistrar) Register(name, description, source string, opts ...component.MigrationOption) error {
	def := migrations.Definition{
		OwnerType:   migrations.OwnerComponent,
		OwnerName:   m.owner,
		Name:        name,
		Description: description,
		Source:      source,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&def)
		}
	}
	return m.reg.Register(def)
}

type scopedEventRegistrar struct {
	owner string
	bus   *events.Bus
}

func (e scopedEventRegistrar) Subscribe(eventName string, handler events.Handler) error {
	return e.bus.Subscribe(eventName, e.owner, handler)
}

type scopedHookRegistrar struct {
	owner string
	reg   *hooks.Registry
}

func (h scopedHookRegistrar) Register(point hooks.Point, fn hooks.Func) error {
	return h.reg.Register(point, h.owner, fn)
}

func cloneDescriptor(d component.Descriptor) component.Descriptor {
	cp := d
	cp.Dependencies = append([]component.ID(nil), d.Dependencies...)
	return cp
}
