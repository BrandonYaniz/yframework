package application_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/BrandonYaniz/yframework/application"
	"github.com/BrandonYaniz/yframework/component"
	"github.com/BrandonYaniz/yframework/config"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/hooks"
)

type stubComponent struct {
	desc     component.Descriptor
	onReg    func(r component.Registrar) error
	regOrder *[]string
}

func (s *stubComponent) Descriptor() component.Descriptor { return s.desc }
func (s *stubComponent) Register(r component.Registrar) error {
	if s.regOrder != nil {
		*s.regOrder = append(*s.regOrder, string(r.ComponentID()))
	}
	if s.onReg != nil {
		return s.onReg(r)
	}
	return nil
}

func validTestConfig() *config.Config {
	cfg := config.Defaults()
	cfg.Application.Name = "testapp"
	cfg.Server.SocketPath = "/tmp/testapp.sock"
	cfg.Server.PublicOrigin = "https://example.com"
	cfg.Database.Host = "127.0.0.1"
	cfg.Database.Name = "testdb"
	cfg.Database.User = "testuser"
	return &cfg
}

func TestBuilderDeterministicRegistrationFreezeAndValidation(t *testing.T) {
	var regOrder []string

	b, err := application.NewBuilder(validTestConfig(), nil)
	if err != nil {
		t.Fatalf("NewBuilder failed: %v", err)
	}

	// Register out of dependency order: comments -> articles -> media.
	cComments := &stubComponent{
		desc:     component.Descriptor{ID: "comments", Version: "1.0.0", Dependencies: []component.ID{"articles"}},
		regOrder: &regOrder,
		onReg: func(r component.Registrar) error {
			if err := r.Migrations().Register("0001_comments", "init", "CREATE TABLE comments (id INT)"); err != nil {
				return err
			}
			return r.Hooks().Register("app.ready", func(ctx context.Context, payload any) error { return nil })
		},
	}
	cArticles := &stubComponent{
		desc:     component.Descriptor{ID: "articles", Version: "1.0.0", Dependencies: []component.ID{"media"}},
		regOrder: &regOrder,
		onReg: func(r component.Registrar) error {
			return r.Migrations().Register("0001_articles", "init", "CREATE TABLE articles (id INT)")
		},
	}
	cMedia := &stubComponent{
		desc:     component.Descriptor{ID: "media", Version: "1.0.0"},
		regOrder: &regOrder,
	}

	for _, c := range []component.Component{cComments, cArticles, cMedia} {
		if err := b.RegisterComponent(c); err != nil {
			t.Fatalf("RegisterComponent(%s): %v", c.Descriptor().ID, err)
		}
	}

	// Duplicate registration rejected.
	if err := b.RegisterComponent(cMedia); !yerrors.IsCode(err, yerrors.CodeConflict) {
		t.Fatalf("expected CodeConflict for duplicate component, got %v", err)
	}

	app, err := b.Build()
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	wantOrder := []string{"media", "articles", "comments"}
	if !reflect.DeepEqual(regOrder, wantOrder) {
		t.Fatalf("registration order = %v, want %v", regOrder, wantOrder)
	}
	if !reflect.DeepEqual(app.ComponentOrder(), wantOrder) {
		t.Fatalf("ComponentOrder() = %v, want %v", app.ComponentOrder(), wantOrder)
	}

	// All registries must be frozen after Build.
	if !app.Migrations().IsFrozen() || !app.Events().IsFrozen() || !app.Hooks().IsFrozen() {
		t.Fatalf("expected all registries frozen after Build")
	}
	if err := b.RegisterComponent(&stubComponent{desc: component.Descriptor{ID: "late", Version: "1.0.0"}}); !yerrors.IsCode(err, yerrors.CodeFrozen) {
		t.Fatalf("expected CodeFrozen on late component registration, got %v", err)
	}
	if err := app.Hooks().Register(hooks.Point("late"), "owner", func(ctx context.Context, payload any) error { return nil }); !yerrors.IsCode(err, yerrors.CodeFrozen) {
		t.Fatalf("expected CodeFrozen on late hook registration, got %v", err)
	}
}

func TestBuilderRejectsMissingDependencyAndCycleBeforeDB(t *testing.T) {
	// Missing dependency.
	b1, _ := application.NewBuilder(validTestConfig(), nil)
	_ = b1.RegisterComponent(&stubComponent{
		desc: component.Descriptor{ID: "comments", Version: "1.0.0", Dependencies: []component.ID{"articles"}},
	})
	if _, err := b1.Build(); !yerrors.IsCode(err, yerrors.CodeComposition) {
		t.Fatalf("expected CodeComposition for missing dependency, got %v", err)
	}

	// Cycle.
	b2, _ := application.NewBuilder(validTestConfig(), nil)
	_ = b2.RegisterComponent(&stubComponent{
		desc: component.Descriptor{ID: "a", Version: "1.0.0", Dependencies: []component.ID{"b"}},
	})
	_ = b2.RegisterComponent(&stubComponent{
		desc: component.Descriptor{ID: "b", Version: "1.0.0", Dependencies: []component.ID{"a"}},
	})
	if _, err := b2.Build(); !yerrors.IsCode(err, yerrors.CodeComposition) {
		t.Fatalf("expected CodeComposition for cycle, got %v", err)
	}
}
