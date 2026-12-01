// Package application provides application-level components and runtime management.
package application

import (
	"fmt"
	"github.com/BrandonYaniz/yframework/internal/registry"
)

// ApplicationBuilder is responsible for building applications with registered components.
type ApplicationBuilder struct {
	registrar *registry.ComponentRegistrar
}

// NewApplicationBuilder creates a new application builder.
func NewApplicationBuilder() *ApplicationBuilder {
	return &ApplicationBuilder{
		registrar: registry.NewComponentRegistrar(),
	}
}

// RegisterComponent registers a component with the application builder.
func (ab *ApplicationBuilder) RegisterComponent(id string, constructor func() interface{}, dependencies ...string) error {
	return ab.registrar.RegisterComponent(id, constructor, dependencies...)
}

// RegisterService registers a service with the application builder.
func (ab *ApplicationBuilder) RegisterService(id string, constructor func() interface{}, dependencies ...string) error {
	return ab.registrar.RegisterService(id, constructor, dependencies...)
}

// Build validates and builds the application.
// This method validates the composition before any database mutations.
func (ab *ApplicationBuilder) Build() (*Application, error) {
	// Validate that all dependencies can be resolved
	err := ab.ValidateComposition()
	if err != nil {
		return nil, fmt.Errorf("composition validation failed: %w", err)
	}

	// Freeze the registry to prevent further modifications
	ab.registrar.FreezeRegistry()

	return &Application{
		registrar: ab.registrar,
	}, nil
}

// Application represents a built application with its registered components.
type Application struct {
	registrar *registry.ComponentRegistrar
}

// GetComponent retrieves a component by ID.
func (app *Application) GetComponent(id string) (interface{}, bool) {
	// In a real implementation, this would return the actual component instance
	if app.registrar == nil {
		return nil, false
	}

	// Get the registry and retrieve component
	registry := app.registrar.GetRegistry()
	component, exists := registry.Get(id)
	if !exists {
		return nil, false
	}

	// Return a new instance of the component (this is a simplified implementation)
	return component.Constructor(), true
}

// Run executes the application.
func (app *Application) Run() error {
	// In a real implementation, this would initialize and run the application
	// This is a placeholder that at least logs something to indicate execution
	fmt.Println("Application started successfully")

	// In a real implementation, this would:
	// 1. Initialize all registered components in dependency order
	// 2. Start any background services or workers
	// 3. Handle application lifecycle events

	return nil
}

// ValidateComposition performs validation of the application composition.
func (ab *ApplicationBuilder) ValidateComposition() error {
	// In a real implementation, this would validate:
	// - No cycles in dependency graph
	// - All dependencies exist
	// - No duplicate registrations
	// - Valid component configurations

	// For now, we'll just check that the registry can be validated
	registry := ab.registrar.GetRegistry()

	// This is a simplified validation - in a real implementation,
	// this would use the dependency graph to validate cycles and dependencies
	components := registry.List()

	// Basic validation: ensure no components with duplicate names
	seen := make(map[string]bool)
	for _, id := range components {
		if seen[id] {
			return fmt.Errorf("duplicate component registration: %s", id)
		}
		seen[id] = true
	}

	return nil
}
