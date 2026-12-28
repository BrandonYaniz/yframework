package migrations_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/testdb"
	"github.com/BrandonYaniz/yframework/logging"
	"github.com/BrandonYaniz/yframework/mariadb"
	"github.com/BrandonYaniz/yframework/migrations"
	"github.com/BrandonYaniz/yframework/transaction"
)

func TestMigrationEmptyToCurrentOrderAndRepeat(t *testing.T) {
	_, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	var logBuf bytes.Buffer
	logger := logging.NewStructuredLogger(logging.Options{
		Service: "test",
		Level:   logging.LevelInfo,
		Output:  &logBuf,
	})

	reg := migrations.NewRegistry()
	// Register out of order to verify canonical framework -> application -> component dependency order.
	mustRegister(t, reg, migrations.Definition{
		OwnerType: migrations.OwnerComponent,
		OwnerName: "comments",
		Name:      "0001_init",
		Source: `CREATE TABLE comments (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			article_id BIGINT UNSIGNED NOT NULL,
			body TEXT NOT NULL,
			CONSTRAINT fk_comments_article FOREIGN KEY (article_id) REFERENCES articles(id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	})
	mustRegister(t, reg, migrations.Definition{
		OwnerType: migrations.OwnerComponent,
		OwnerName: "articles",
		Name:      "0001_init",
		Source: `CREATE TABLE articles (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			title VARCHAR(200) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	})
	mustRegister(t, reg, migrations.Definition{
		OwnerType: migrations.OwnerApplication,
		OwnerName: "ycms",
		Name:      "0001_init",
		Source: `CREATE TABLE app_config_probe (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			k VARCHAR(64) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	})
	mustRegister(t, reg, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0001_init",
		Source: `CREATE TABLE framework_probe (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			label VARCHAR(64) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	})
	reg.Freeze()

	runner := migrations.NewRunner(db, reg, migrations.RunnerOptions{
		Logger: logger,
	})

	// First run: all 4 apply in exact order (comments FK depends on articles existing first!).
	report, err := runner.Run(ctx, []string{"articles", "comments"})
	if err != nil {
		t.Fatalf("first migration run failed: %v", err)
	}
	if len(report.Applied) != 4 || len(report.Skipped) != 0 {
		t.Fatalf("unexpected first run counts: applied=%d skipped=%d", len(report.Applied), len(report.Skipped))
	}

	// Verify real tables exist and accept writes.
	if _, err := db.ExecContext(ctx, `INSERT INTO articles (title) VALUES ('Hello')`); err != nil {
		t.Fatalf("articles table not created properly: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO comments (article_id, body) VALUES (1, 'Nice')`); err != nil {
		t.Fatalf("comments table/FK not created properly: %v", err)
	}

	// Verify owner-qualified history rows in framework_migrations (all 4 share name 0001_init without colliding).
	applied, err := migrations.NewHistoryStore().ListApplied(ctx, db)
	if err != nil {
		t.Fatalf("ListApplied failed: %v", err)
	}
	if len(applied) != 4 {
		t.Fatalf("got %d history rows, want 4", len(applied))
	}
	for _, rec := range applied {
		if len(rec.Checksum) != 64 {
			t.Fatalf("expected 64-char hex checksum in DB, got %q", rec.Checksum)
		}
	}

	// Second run: safe no-op.
	report2, err := runner.Run(ctx, []string{"articles", "comments"})
	if err != nil {
		t.Fatalf("repeat migration run failed: %v", err)
	}
	if len(report2.Applied) != 0 || len(report2.Skipped) != 4 {
		t.Fatalf("unexpected repeat run counts: applied=%d skipped=%d", len(report2.Applied), len(report2.Skipped))
	}

	if !strings.Contains(logBuf.String(), `"event":"migration.completed"`) {
		t.Fatalf("expected structured migration.completed log events, got: %s", logBuf.String())
	}
}

func TestMigrationChecksumDriftFailsBeforeRunningPending(t *testing.T) {
	_, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	reg1 := migrations.NewRegistry()
	mustRegister(t, reg1, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0001_base",
		Source:    `CREATE TABLE drift_base (id BIGINT UNSIGNED PRIMARY KEY) ENGINE=InnoDB`,
	})
	if _, err := migrations.NewRunner(db, reg1, migrations.RunnerOptions{}).Run(ctx, nil); err != nil {
		t.Fatalf("initial run failed: %v", err)
	}

	// New registry alters 0001_base SQL AND adds 0002_pending.
	reg2 := migrations.NewRegistry()
	mustRegister(t, reg2, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0001_base",
		Source:    `CREATE TABLE drift_base (id BIGINT UNSIGNED PRIMARY KEY, extra INT) ENGINE=InnoDB`,
	})
	mustRegister(t, reg2, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0002_pending",
		Source:    `CREATE TABLE should_not_exist (id BIGINT UNSIGNED PRIMARY KEY) ENGINE=InnoDB`,
	})

	_, err := migrations.NewRunner(db, reg2, migrations.RunnerOptions{}).Run(ctx, nil)
	if !yerrors.IsCode(err, yerrors.CodeMigration) {
		t.Fatalf("expected CodeMigration on checksum drift, got %v", err)
	}

	// Verify 0002_pending was NOT executed.
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'should_not_exist'`).Scan(&count); err != nil {
		t.Fatalf("check table existence: %v", err)
	}
	if count != 0 {
		t.Fatalf("pending migration executed despite checksum drift")
	}
}

func TestMigrationFailureAndVerifyFailureDoNotMarkApplied(t *testing.T) {
	_, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	reg := migrations.NewRegistry()
	mustRegister(t, reg, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0001_ok",
		Source:    `CREATE TABLE ok_table (id BIGINT UNSIGNED PRIMARY KEY) ENGINE=InnoDB`,
	})
	mustRegister(t, reg, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0002_bad_sql",
		Source:    `CREATE TABL broken_syntax (id INT)`,
	})

	report, err := migrations.NewRunner(db, reg, migrations.RunnerOptions{}).Run(ctx, nil)
	if !yerrors.IsCode(err, yerrors.CodeMigration) {
		t.Fatalf("expected CodeMigration on bad SQL, got %v", err)
	}
	if len(report.Applied) != 1 || report.Applied[0].Name != "0001_ok" {
		t.Fatalf("expected 0001_ok applied and 0002_bad_sql not applied, got %+v", report.Applied)
	}

	applied, err := migrations.NewHistoryStore().ListApplied(ctx, db)
	if err != nil {
		t.Fatalf("ListApplied: %v", err)
	}
	if len(applied) != 1 || applied[0].Name != "0001_ok" {
		t.Fatalf("unexpected history rows after failure: %+v", applied)
	}

	// Also test Verify callback rejecting an applied DDL before recording history.
	regVerify := migrations.NewRegistry()
	mustRegister(t, regVerify, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0001_ok",
		Source:    `CREATE TABLE ok_table (id BIGINT UNSIGNED PRIMARY KEY) ENGINE=InnoDB`,
	})
	mustRegister(t, regVerify, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0002_verify_fail",
		Source:    `CREATE TABLE verify_probe (id BIGINT UNSIGNED PRIMARY KEY) ENGINE=InnoDB`,
		Verify: func(ctx context.Context, exec transaction.Executor) error {
			return errors.New("post-ddl invariant failed")
		},
	})
	_, err = migrations.NewRunner(db, regVerify, migrations.RunnerOptions{}).Run(ctx, nil)
	if !yerrors.IsCode(err, yerrors.CodeMigration) {
		t.Fatalf("expected CodeMigration on verify failure, got %v", err)
	}
	applied, err = migrations.NewHistoryStore().ListApplied(ctx, db)
	if err != nil {
		t.Fatalf("ListApplied: %v", err)
	}
	if len(applied) != 1 {
		t.Fatalf("failed verify migration should not be recorded applied, got %+v", applied)
	}
}

func TestMigrationPartialDDLRecovery(t *testing.T) {
	_, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	// Simulate an earlier crash where DDL succeeded for step 1 of a multi-step migration
	// before step 2 / history recording could complete.
	attempt := 0
	reg := migrations.NewRegistry()
	mustRegister(t, reg, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0001_partial_recoverable",
		Source:    `-- recoverable 2-step migration`,
		Up: func(ctx context.Context, exec transaction.Executor) error {
			attempt++
			if _, err := exec.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS partial_step_one (id BIGINT UNSIGNED PRIMARY KEY) ENGINE=InnoDB`); err != nil {
				return err
			}
			if attempt == 1 {
				return errors.New("simulated crash before step 2")
			}
			_, err := exec.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS partial_step_two (id BIGINT UNSIGNED PRIMARY KEY) ENGINE=InnoDB`)
			return err
		},
	})

	runner := migrations.NewRunner(db, reg, migrations.RunnerOptions{})
	if _, err := runner.Run(ctx, nil); err == nil {
		t.Fatalf("expected first attempt to fail")
	}
	// History must NOT have recorded 0001_partial_recoverable yet.
	applied, err := migrations.NewHistoryStore().ListApplied(ctx, db)
	if err != nil || len(applied) != 0 {
		t.Fatalf("expected 0 applied rows after crash, got %d (err=%v)", len(applied), err)
	}

	// Second run recovers from partial DDL and records applied.
	report, err := runner.Run(ctx, nil)
	if err != nil {
		t.Fatalf("recovery run failed: %v", err)
	}
	if len(report.Applied) != 1 {
		t.Fatalf("expected 1 applied migration on recovery, got %d", len(report.Applied))
	}
}

func TestAdvisoryLockContentionSerializationAndCrashRelease(t *testing.T) {
	cfg, db1 := testdb.RequireDatabase(t)
	ctx := context.Background()

	// Open a second independent connection handle to the same isolated test database.
	db2, err := mariadb.OpenStartup(ctx, cfg)
	if err != nil {
		t.Fatalf("open second connection: %v", err)
	}
	defer db2.Close()

	lockName := "yframework:test:lock:" + cfg.Name

	// 1. Acquire lock on db1; db2 with 0s timeout must immediately fail with CodeLockContention.
	guard1, err := migrations.AcquireLock(ctx, db1, lockName, 2*time.Second)
	if err != nil {
		t.Fatalf("AcquireLock(db1) failed: %v", err)
	}
	if err := guard1.VerifyHeld(ctx); err != nil {
		t.Fatalf("VerifyHeld(guard1) failed: %v", err)
	}

	if _, err := migrations.AcquireLock(ctx, db2, lockName, 0); !yerrors.IsCode(err, yerrors.CodeLockContention) {
		t.Fatalf("expected CodeLockContention on db2 while db1 holds lock, got %v", err)
	}

	// 2. Concurrent waiter on db2 blocks until db1 releases, then acquires cleanly.
	var wg sync.WaitGroup
	var db2Err error
	wg.Add(1)
	go func() {
		defer wg.Done()
		g2, err := migrations.AcquireLock(ctx, db2, lockName, 5*time.Second)
		if err != nil {
			db2Err = err
			return
		}
		db2Err = g2.Release(ctx)
	}()

	time.Sleep(150 * time.Millisecond)
	if err := guard1.Release(ctx); err != nil {
		t.Fatalf("Release(guard1) failed: %v", err)
	}
	wg.Wait()
	if db2Err != nil {
		t.Fatalf("concurrent db2 acquire/release failed: %v", db2Err)
	}

	// 3. Simulated crashed owning connection: close dbCrash without calling Release;
	// MariaDB automatically releases the session lock so db2 can acquire it immediately.
	dbCrash, err := mariadb.OpenStartup(ctx, cfg)
	if err != nil {
		t.Fatalf("open crash connection: %v", err)
	}
	crashGuard, err := migrations.AcquireLock(ctx, dbCrash, lockName, 2*time.Second)
	if err != nil {
		t.Fatalf("AcquireLock(dbCrash) failed: %v", err)
	}
	// Close the underlying pinned connection & DB handle directly without RELEASE_LOCK.
	_ = crashGuard.Conn().Close()
	_ = dbCrash.Close()

	guardAfterCrash, err := migrations.AcquireLock(ctx, db2, lockName, 2*time.Second)
	if err != nil {
		t.Fatalf("expected lock to be released by MariaDB after crashed connection closed: %v", err)
	}
	if err := guardAfterCrash.Release(ctx); err != nil {
		t.Fatalf("Release(guardAfterCrash) failed: %v", err)
	}
}

func TestUnsupportedMariaDBMutatesNothing(t *testing.T) {
	_, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	reg := migrations.NewRegistry()
	mustRegister(t, reg, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0001_should_not_run",
		Source:    `CREATE TABLE unsupported_probe (id INT PRIMARY KEY) ENGINE=InnoDB`,
	})

	runner := migrations.NewRunner(db, reg, migrations.RunnerOptions{
		MinVersion: mariadb.Version{Major: 99, Minor: 0, Patch: 0},
	})
	_, err := runner.Run(ctx, nil)
	if !yerrors.IsCode(err, yerrors.CodeUnsupportedDB) {
		t.Fatalf("expected CodeUnsupportedDB, got %v", err)
	}

	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE()`).Scan(&count); err != nil {
		t.Fatalf("count tables: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected zero tables created on unsupported MariaDB, found %d", count)
	}
}

func TestCLIServiceNonMutatingValidateAndStatus(t *testing.T) {
	_, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	reg := migrations.NewRegistry()
	mustRegister(t, reg, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0001_cli_probe",
		Source:    `CREATE TABLE cli_probe (id BIGINT UNSIGNED PRIMARY KEY) ENGINE=InnoDB`,
	})

	svc := migrations.NewCLIService(db, reg, nil, migrations.RunnerOptions{})

	// Validate on empty DB must succeed and MUST NOT create framework_migrations.
	vrep, err := svc.Validate(ctx)
	if err != nil {
		t.Fatalf("Validate on empty DB failed: %v", err)
	}
	if vrep.HistoryExists || vrep.PendingCount != 1 || vrep.DriftCount != 0 {
		t.Fatalf("unexpected Validate report on empty DB: %+v", vrep)
	}
	exists, err := migrations.NewHistoryStore().TableExists(ctx, db)
	if err != nil || exists {
		t.Fatalf("Validate mutated schema by creating framework_migrations (exists=%v err=%v)", exists, err)
	}

	// Migrate applies the pending migration.
	if _, err := svc.Migrate(ctx); err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}

	entries, err := svc.Status(ctx)
	if err != nil || len(entries) != 1 || entries[0].State != migrations.StatusApplied {
		t.Fatalf("unexpected Status after Migrate: %+v (err=%v)", entries, err)
	}

	// Modified checksum must fail Validate without mutating DB.
	regDrifted := migrations.NewRegistry()
	mustRegister(t, regDrifted, migrations.Definition{
		OwnerType: migrations.OwnerFramework,
		OwnerName: "yframework",
		Name:      "0001_cli_probe",
		Source:    `CREATE TABLE cli_probe (id BIGINT UNSIGNED PRIMARY KEY, drifted INT) ENGINE=InnoDB`,
	})
	driftedSvc := migrations.NewCLIService(db, regDrifted, nil, migrations.RunnerOptions{})
	vrep2, err := driftedSvc.Validate(ctx)
	if !yerrors.IsCode(err, yerrors.CodeMigration) {
		t.Fatalf("expected CodeMigration on drifted Validate, got %v", err)
	}
	if vrep2.DriftCount != 1 {
		t.Fatalf("expected DriftCount=1, got %d", vrep2.DriftCount)
	}
}

func mustRegister(t *testing.T, reg *migrations.Registry, def migrations.Definition) {
	t.Helper()
	if err := reg.Register(def); err != nil {
		t.Fatalf("Register(%s) failed: %v", def.Identity(), err)
	}
}
