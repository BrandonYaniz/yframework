// Package application provides validated application composition, deterministic
// component registration, atomic registry freeze, and runtime startup/shutdown handoff.
//
// Applications own `main` and construct yFramework via application.NewBuilder.
// This package intentionally exposes no runtime service locator or generic
// dependency lookup.
package application

import (
	"context"
	"fmt"
	"sync"

	"github.com/BrandonYaniz/yframework/action"
	"github.com/BrandonYaniz/yframework/auth"
	"github.com/BrandonYaniz/yframework/authorization"
	"github.com/BrandonYaniz/yframework/cache"
	"github.com/BrandonYaniz/yframework/component"
	"github.com/BrandonYaniz/yframework/config"
	"github.com/BrandonYaniz/yframework/config/settings"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/events"
	"github.com/BrandonYaniz/yframework/hooks"
	"github.com/BrandonYaniz/yframework/internal/registry"
	"github.com/BrandonYaniz/yframework/logging"
	"github.com/BrandonYaniz/yframework/mariadb"
	"github.com/BrandonYaniz/yframework/migrations"
	"github.com/BrandonYaniz/yframework/render"
	"github.com/BrandonYaniz/yframework/route"
	"github.com/BrandonYaniz/yframework/server"
	"github.com/BrandonYaniz/yframework/widget"
)

// Builder composes an application's static configuration, migrations, renderers,
// and components prior to any database connection or mutation.
type Builder struct {
	mu          sync.Mutex
	built       bool
	cfg         *config.Config
	logger      logging.Logger
	components  *registry.FrozenMap[component.Component]
	descriptors *registry.FrozenMap[component.Descriptor]
	migrations  *migrations.Registry
	permissions *authorization.Registry
	actions     *action.Registry
	widgets     *widget.Registry
	settings    *settings.SettingRegistry
	renderers   *render.Registry
	htmlRend    *render.HTMLRenderer
	events      *events.Bus
	hooks       *hooks.Registry
}

// NewBuilder validates static deployment configuration and initializes a Builder
// preloaded with canonical framework schema migrations and built-in JSON/Text/None renderers.
func NewBuilder(cfg *config.Config, logger logging.Logger) (*Builder, error) {
	if cfg == nil {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, "deployment configuration is required")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	migReg := migrations.NewRegistry()
	for _, list := range [][]migrations.Definition{
		auth.Migrations(),
		route.Migrations(),
		widget.Migrations(),
		settings.Migrations(),
	} {
		for _, m := range list {
			if err := migReg.Register(m); err != nil {
				return nil, err
			}
		}
	}

	rendReg := render.NewRegistry()
	_ = rendReg.Register(render.NewJSONRenderer())
	_ = rendReg.Register(render.NewTextRenderer())
	_ = rendReg.Register(render.NewNoneRenderer())

	return &Builder{
		cfg:         cfg,
		logger:      logger,
		components:  registry.NewFrozenMap[component.Component](nil),
		descriptors: registry.NewFrozenMap[component.Descriptor](cloneDescriptor),
		migrations:  migReg,
		permissions: authorization.NewRegistry(),
		actions:     action.NewRegistry(),
		widgets:     widget.NewRegistry(),
		settings:    settings.NewRegistry(),
		renderers:   rendReg,
		events:      events.NewBus(logger),
		hooks:       hooks.NewRegistry(),
	}, nil
}

// RegisterHTMLRenderer configures and registers the built-in Go html/template renderer.
func (b *Builder) RegisterHTMLRenderer(opts render.HTMLOptions) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.built {
		return yerrors.New(yerrors.CodeFrozen, "cannot register renderer after application Build")
	}
	h, err := render.NewHTMLRenderer(opts)
	if err != nil {
		return err
	}
	if err := b.renderers.Register(h); err != nil {
		return err
	}
	b.htmlRend = h
	return nil
}

// RegisterRenderer registers an additional custom Renderer prior to Build.
func (b *Builder) RegisterRenderer(r render.Renderer) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.built {
		return yerrors.New(yerrors.CodeFrozen, "cannot register renderer after application Build")
	}
	return b.renderers.Register(r)
}

// RegisterFrameworkMigration registers an additional framework-owned migration prior to Build.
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
	if err := b.cfg.Validate(); err != nil {
		return nil, err
	}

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

	for _, id := range order {
		comp, ok := b.components.Get(id)
		if !ok {
			return nil, yerrors.New(yerrors.CodeComposition, fmt.Sprintf("component %q missing during registration", id))
		}
		reg := &scopedComponentRegistrar{
			id:          component.ID(id),
			migrations:  b.migrations,
			permissions: b.permissions,
			actions:     b.actions,
			widgets:     b.widgets,
			settings:    b.settings,
			events:      b.events,
			hooks:       b.hooks,
		}
		if err := comp.Register(reg); err != nil {
			return nil, yerrors.Wrap(err, yerrors.CodeComposition, fmt.Sprintf("component %q registration failed", id))
		}
	}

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

	// Atomically freeze all static registries before any DB or network activity.
	b.components.Freeze()
	b.descriptors.Freeze()
	b.migrations.Freeze()
	b.permissions.Freeze()
	b.actions.Freeze()
	b.widgets.Freeze()
	b.settings.Freeze()
	b.renderers.Freeze()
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
		permissions:    b.permissions,
		actions:        b.actions,
		widgets:        b.widgets,
		settings:       b.settings,
		renderers:      b.renderers,
		htmlRend:       b.htmlRend,
		events:         b.events,
		hooks:          b.hooks,
		cache:          cacheMgr,
	}, nil
}

// Application represents a statically validated, frozen yFramework composition.
type Application struct {
	cfg            *config.Config
	logger         logging.Logger
	componentOrder []string
	descriptors    *registry.FrozenMap[component.Descriptor]
	migrations     *migrations.Registry
	permissions    *authorization.Registry
	actions        *action.Registry
	widgets        *widget.Registry
	settings       *settings.SettingRegistry
	renderers      *render.Registry
	htmlRend       *render.HTMLRenderer
	events         *events.Bus
	hooks          *hooks.Registry
	cache          *cache.Manager
}

func (a *Application) Config() *config.Config               { return a.cfg }
func (a *Application) Migrations() *migrations.Registry     { return a.migrations }
func (a *Application) Permissions() *authorization.Registry { return a.permissions }
func (a *Application) Actions() *action.Registry            { return a.actions }
func (a *Application) Widgets() *widget.Registry            { return a.widgets }
func (a *Application) Settings() *settings.SettingRegistry  { return a.settings }
func (a *Application) Renderers() *render.Registry          { return a.renderers }
func (a *Application) Events() *events.Bus                  { return a.events }
func (a *Application) Hooks() *hooks.Registry               { return a.hooks }
func (a *Application) Cache() *cache.Manager                { return a.cache }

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
// the migration advisory lock, applies all pending migrations, and closes the startup connection.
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

// Runtime holds the live database pools, services, validated route/widget/settings
// snapshots, and Unix-socket HTTP server constructed by Application.StartRuntime.
type Runtime struct {
	Pools    *mariadb.Pools
	Auth     *auth.Service
	Authz    *authorization.Checker
	Settings *settings.RuntimeSettingsStore
	Routes   *route.SnapshotHolder
	Widgets  *widget.SnapshotHolder
	Server   *server.Server
}

// RuntimeOptions supplies optional initial widget snapshot or startup flags.
type RuntimeOptions struct {
	SkipAutoMigrate bool
	WidgetSnapshot  *widget.Snapshot
}

// StartRuntime executes the canonical startup sequence:
//  1. Startup MariaDB connection -> compatibility -> pending migrations -> close startup conn
//  2. Open separate foreground & background MariaDB pools
//  3. Construct auth, authorization, runtime settings, and validated MariaDB route snapshot
//  4. Construct and bind the Unix-socket HTTP server (ready=false until caller calls SetReady(true) or Serve)
func (a *Application) StartRuntime(ctx context.Context, opts RuntimeOptions) (*Runtime, error) {
	if !opts.SkipAutoMigrate {
		if _, err := a.Migrate(ctx); err != nil {
			return nil, err
		}
	}

	pools, err := mariadb.OpenPools(ctx, a.cfg.Database)
	if err != nil {
		return nil, err
	}

	cleanupOnErr := func(retErr error) (*Runtime, error) {
		_ = pools.Close()
		return nil, retErr
	}

	authSvc, err := auth.NewService(auth.ServiceOptions{
		DB:           pools.Foreground,
		AuthConfig:   a.cfg.Auth,
		PublicOrigin: a.cfg.Server.PublicOrigin,
		Logger:       a.logger,
	})
	if err != nil {
		return cleanupOnErr(err)
	}

	authzChecker, err := authorization.NewChecker(authorization.CheckerOptions{
		DB:               pools.Foreground,
		Registry:         a.permissions,
		CacheManager:     a.cache,
		Logger:           a.logger,
		RecentAuthWindow: a.cfg.Auth.RecentAuthWindow.Duration,
	})
	if err != nil {
		return cleanupOnErr(err)
	}

	settingsStore, err := settings.NewStore(pools.Foreground, a.settings, nil)
	if err != nil {
		return cleanupOnErr(err)
	}
	if err := settingsStore.Reload(ctx); err != nil {
		return cleanupOnErr(err)
	}

	compilerOpts := route.CompilerOptions{
		Actions:       a.actions,
		Permissions:   a.permissions,
		RendererNames: a.renderers.Names(),
	}
	if a.htmlRend != nil {
		compilerOpts.HasHTMLTemplate = a.htmlRend.HasTemplate
	}
	routeSnap, err := route.LoadFromDB(ctx, pools.Foreground, compilerOpts)
	if err != nil {
		return cleanupOnErr(err)
	}
	routeHolder := &route.SnapshotHolder{}
	routeHolder.Swap(routeSnap)

	widgetHolder := &widget.SnapshotHolder{}
	if opts.WidgetSnapshot != nil {
		widgetHolder.Swap(opts.WidgetSnapshot)
	}

	srv, err := server.New(server.Options{
		Config:        a.cfg,
		Logger:        a.logger,
		Auth:          authSvc,
		Authorization: authzChecker,
		Actions:       a.actions,
		Renderers:     a.renderers,
		Routes:        routeHolder,
		Widgets:       widgetHolder,
	})
	if err != nil {
		return cleanupOnErr(err)
	}

	if err := srv.Bind(); err != nil {
		return cleanupOnErr(err)
	}

	return &Runtime{
		Pools:    pools,
		Auth:     authSvc,
		Authz:    authzChecker,
		Settings: settingsStore,
		Routes:   routeHolder,
		Widgets:  widgetHolder,
		Server:   srv,
	}, nil
}

// Shutdown executes QUIESCE -> DRAIN -> CLOSE DATABASE cleanly.
func (r *Runtime) Shutdown(ctx context.Context) error {
	if r == nil {
		return nil
	}
	var srvErr error
	if r.Server != nil {
		srvErr = r.Server.Shutdown(ctx)
	}
	var dbErr error
	if r.Pools != nil {
		dbErr = r.Pools.Close()
	}
	if srvErr != nil {
		return srvErr
	}
	return dbErr
}

type scopedComponentRegistrar struct {
	id          component.ID
	migrations  *migrations.Registry
	permissions *authorization.Registry
	actions     *action.Registry
	widgets     *widget.Registry
	settings    *settings.SettingRegistry
	events      *events.Bus
	hooks       *hooks.Registry
}

func (r *scopedComponentRegistrar) ComponentID() component.ID { return r.id }
func (r *scopedComponentRegistrar) Migrations() component.MigrationRegistrar {
	return scopedMigrationRegistrar{owner: string(r.id), reg: r.migrations}
}
func (r *scopedComponentRegistrar) Permissions() component.PermissionRegistrar {
	return scopedPermissionRegistrar{owner: string(r.id), reg: r.permissions}
}
func (r *scopedComponentRegistrar) Actions() *action.Registry { return r.actions }
func (r *scopedComponentRegistrar) Widgets() component.WidgetRegistrar {
	return scopedWidgetRegistrar{owner: string(r.id), reg: r.widgets}
}
func (r *scopedComponentRegistrar) Settings() *settings.SettingRegistry { return r.settings }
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

type scopedPermissionRegistrar struct {
	owner string
	reg   *authorization.Registry
}

func (p scopedPermissionRegistrar) Register(name authorization.Permission, description string, allowForApplications bool) error {
	return p.reg.Register(authorization.PermissionDefinition{
		Name:                 name,
		Owner:                p.owner,
		Description:          description,
		AllowForApplications: allowForApplications,
	})
}

type scopedWidgetRegistrar struct {
	owner string
	reg   *widget.Registry
}

func (w scopedWidgetRegistrar) Register(def widget.Definition) error {
	def.Owner = w.owner
	return w.reg.Register(def)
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
