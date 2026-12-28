package settings_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/BrandonYaniz/yframework/auth"
	"github.com/BrandonYaniz/yframework/config/settings"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/testdb"
	"github.com/BrandonYaniz/yframework/migrations"
)

func TestRuntimeSettingsPrecedenceRevisionsAndAtomicRollbackOnInvalidCandidate(t *testing.T) {
	_, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	regMig := migrations.NewRegistry()
	for _, m := range auth.Migrations() {
		_ = regMig.Register(m)
	}
	for _, m := range settings.Migrations() {
		_ = regMig.Register(m)
	}
	if _, err := migrations.NewRunner(db, regMig, migrations.RunnerOptions{}).Run(ctx, nil); err != nil {
		t.Fatalf("run migrations: %v", err)
	}

	sReg := settings.NewRegistry()
	if err := settings.Register(sReg, "site.title", "ycms", "Public site title", true, false, "Default Title", func(v string) error {
		if len(v) < 3 {
			return fmt.Errorf("too short")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := settings.Register(sReg, "server.static_only", "core", "Deployment only", false, false, 10, nil); err != nil {
		t.Fatal(err)
	}
	sReg.Freeze()

	store, err := settings.NewStore(db, sReg, map[string]any{
		"site.title": "TOML Title",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Precedence: TOML overrides compiled default.
	if v, ok := settings.Get[string](store.Snapshot(), "site.title"); !ok || v != "TOML Title" {
		t.Fatalf("expected TOML override, got %q (ok=%v)", v, ok)
	}

	// Deployment-only setting cannot be updated in MariaDB.
	if _, err := store.Set(ctx, "server.static_only", 99, 0); !yerrors.IsCode(err, yerrors.CodeForbidden) {
		t.Fatalf("expected CodeForbidden on deployment-only setting, got %v", err)
	}

	// Valid MariaDB override supersedes TOML and increments revision to 1.
	rev1, err := store.Set(ctx, "site.title", "Archive Nine", 0)
	if err != nil || rev1 != 1 {
		t.Fatalf("Set rev1 = (%d, %v)", rev1, err)
	}
	if v, _ := settings.Get[string](store.Snapshot(), "site.title"); v != "Archive Nine" {
		t.Fatalf("got %q, want Archive Nine", v)
	}

	// Stale revision rejected with CodeConflict.
	if _, err := store.Set(ctx, "site.title", "Stale Update", 0); !yerrors.IsCode(err, yerrors.CodeConflict) {
		t.Fatalf("expected CodeConflict on stale revision, got %v", err)
	}

	// Corrupt DB row injected directly -> Reload fails AND preserves previously active "Archive Nine" snapshot!
	if _, err := db.ExecContext(ctx, `UPDATE framework_runtime_settings SET value_json = '"x"' WHERE setting_name = 'site.title'`); err != nil {
		t.Fatal(err)
	}
	if err := store.Reload(ctx); !yerrors.IsCode(err, yerrors.CodeValidationFailed) {
		t.Fatalf("expected Reload to reject invalid candidate, got %v", err)
	}
	if v, _ := settings.Get[string](store.Snapshot(), "site.title"); v != "Archive Nine" {
		t.Fatalf("invalid candidate replaced active snapshot: got %q", v)
	}
}
