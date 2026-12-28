package migrations_test

import (
	"context"
	"testing"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/migrations"
	"github.com/BrandonYaniz/yframework/transaction"
)

func TestRegistryDeterministicOrderFreezeAndDuplicates(t *testing.T) {
	reg := migrations.NewRegistry()

	defs := []migrations.Definition{
		{OwnerType: migrations.OwnerComponent, OwnerName: "comments", Name: "0001_init", Source: "CREATE TABLE comments (id INT)"},
		{OwnerType: migrations.OwnerApplication, OwnerName: "ycms", Name: "0001_init", Source: "CREATE TABLE app_meta (id INT)"},
		{OwnerType: migrations.OwnerComponent, OwnerName: "articles", Name: "0001_init", Source: "CREATE TABLE articles (id INT)"},
		{OwnerType: migrations.OwnerFramework, OwnerName: "yframework", Name: "0001_core", Source: "CREATE TABLE framework_core (id INT)"},
		{OwnerType: migrations.OwnerComponent, OwnerName: "articles", Name: "0002_slug", Source: "ALTER TABLE articles ADD COLUMN slug VARCHAR(64)"},
	}

	for _, d := range defs {
		if err := reg.Register(d); err != nil {
			t.Fatalf("Register(%s) failed: %v", d.Identity(), err)
		}
		if len(d.Checksum()) != 64 {
			t.Fatalf("expected 64-char hex checksum, got %q", d.Checksum())
		}
	}

	// Duplicate identity must be rejected.
	if err := reg.Register(defs[0]); !yerrors.IsCode(err, yerrors.CodeConflict) {
		t.Fatalf("expected CodeConflict on duplicate migration, got %v", err)
	}

	// Same migration name under different owners is allowed (verified above for 0001_init).
	// Missing component from componentOrder must fail.
	if _, err := reg.Ordered([]string{"articles"}); !yerrors.IsCode(err, yerrors.CodeComposition) {
		t.Fatalf("expected CodeComposition when component is missing from order, got %v", err)
	}

	// Ordered returns framework -> application -> components in topological order.
	ordered, err := reg.Ordered([]string{"articles", "comments"})
	if err != nil {
		t.Fatalf("Ordered failed: %v", err)
	}
	want := []string{
		"framework:yframework:0001_core",
		"application:ycms:0001_init",
		"component:articles:0001_init",
		"component:articles:0002_slug",
		"component:comments:0001_init",
	}
	if len(ordered) != len(want) {
		t.Fatalf("got %d ordered migrations, want %d", len(ordered), len(want))
	}
	for i, w := range want {
		if got := ordered[i].Identity().String(); got != w {
			t.Errorf("ordered[%d] = %q, want %q", i, got, w)
		}
	}

	// Freeze prevents late mutation.
	reg.Freeze()
	if !reg.IsFrozen() {
		t.Fatalf("expected registry frozen")
	}
	err = reg.Register(migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0002_late",
		Source:    "SELECT 1",
	})
	if !yerrors.IsCode(err, yerrors.CodeFrozen) {
		t.Fatalf("expected CodeFrozen after Freeze, got %v", err)
	}
}

func TestDefinitionValidationRequiresSourceForCustomUp(t *testing.T) {
	reg := migrations.NewRegistry()
	err := reg.Register(migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0001_up_no_source",
		Up: func(ctx context.Context, exec transaction.Executor) error {
			return nil
		},
	})
	if !yerrors.IsCode(err, yerrors.CodeMigration) {
		t.Fatalf("expected CodeMigration when Up lacks canonical Source, got %v", err)
	}
}
