package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/logging"
	"github.com/BrandonYaniz/yframework/mariadb"
)

// RunnerOptions configures deterministic migration execution.
type RunnerOptions struct {
	LockName    string
	LockTimeout time.Duration
	MinVersion  mariadb.Version
	Logger      logging.Logger
}

// RunReport summarizes a completed Migrate execution.
type RunReport struct {
	ServerInfo mariadb.ServerInfo
	Applied    []Identity
	Skipped    []Identity
}

// Runner executes registered migrations deterministically under a pinned MariaDB advisory lock.
type Runner struct {
	db       *sql.DB
	registry *Registry
	history  *HistoryStore
	opts     RunnerOptions
}

// NewRunner creates a Runner for db and registry.
func NewRunner(db *sql.DB, registry *Registry, opts RunnerOptions) *Runner {
	if opts.LockName == "" {
		opts.LockName = DefaultLockName
	}
	if opts.LockTimeout == 0 {
		opts.LockTimeout = 30 * time.Second
	}
	if opts.MinVersion.Major == 0 {
		opts.MinVersion = mariadb.MinSupportedVersion
	}
	return &Runner{
		db:       db,
		registry: registry,
		history:  NewHistoryStore(),
		opts:     opts,
	}
}

// Run verifies MariaDB compatibility, acquires the dedicated advisory lock,
// pre-validates all applied checksums, and executes pending migrations in canonical order.
//
// Applied migrations are recorded only after execution and optional verification succeed.
// Forward-only: if a migration fails, earlier succeeded migrations remain applied and the
// failing migration is never marked applied.
func (r *Runner) Run(ctx context.Context, componentOrder []string) (RunReport, error) {
	if r.db == nil {
		return RunReport{}, yerrors.New(yerrors.CodeDatabase, "database connection is nil")
	}
	if r.registry == nil {
		return RunReport{}, yerrors.New(yerrors.CodeMigration, "migration registry is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ordered, err := r.registry.Ordered(componentOrder)
	if err != nil {
		return RunReport{}, err
	}

	// Step 1: Verify MariaDB release and required capabilities BEFORE acquiring lock or mutating schema.
	serverInfo, err := mariadb.VerifyCompatibility(ctx, r.db, r.opts.MinVersion)
	if err != nil {
		return RunReport{}, err
	}

	// Step 2: Acquire session-scoped advisory lock on a dedicated pinned connection.
	guard, err := AcquireLock(ctx, r.db, r.opts.LockName, r.opts.LockTimeout)
	if err != nil {
		return RunReport{}, err
	}
	defer func() {
		relCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = guard.Release(relCtx)
	}()

	conn := guard.Conn()

	// Step 3: Ensure framework_migrations exists on the pinned connection.
	if err := r.history.EnsureSchema(ctx, conn); err != nil {
		return RunReport{}, err
	}

	// Step 4: Load applied history and pre-validate ALL checksums before running any DDL.
	appliedRows, err := r.history.ListApplied(ctx, conn)
	if err != nil {
		return RunReport{}, err
	}
	appliedByID := make(map[Identity]AppliedRecord, len(appliedRows))
	for _, rec := range appliedRows {
		appliedByID[rec.Identity()] = rec
	}

	for _, def := range ordered {
		id := def.Identity()
		if rec, ok := appliedByID[id]; ok {
			expected := def.Checksum()
			if rec.Checksum != expected {
				return RunReport{}, yerrors.New(
					yerrors.CodeMigration,
					fmt.Sprintf("migration checksum drift detected for %s (applied=%s registered=%s)", id, rec.Checksum, expected),
				)
			}
		}
	}

	report := RunReport{ServerInfo: serverInfo}

	// Step 5: Execute pending migrations sequentially on the pinned lock connection.
	for _, def := range ordered {
		id := def.Identity()
		if _, already := appliedByID[id]; already {
			report.Skipped = append(report.Skipped, id)
			continue
		}

		if err := guard.VerifyHeld(ctx); err != nil {
			return report, err
		}

		checksum := def.Checksum()
		start := time.Now()
		r.logInfo(ctx, "migration.started", "starting migration", id, checksum, 0)

		if err := executeDefinition(ctx, conn, def); err != nil {
			r.logError(ctx, "migration.failed", "migration execution failed", id, checksum, time.Since(start), err)
			return report, yerrors.Wrap(err, yerrors.CodeMigration, fmt.Sprintf("migration %s failed", id))
		}

		if def.Verify != nil {
			if err := def.Verify(ctx, conn); err != nil {
				r.logError(ctx, "migration.verify_failed", "migration verification failed", id, checksum, time.Since(start), err)
				return report, yerrors.Wrap(err, yerrors.CodeMigration, fmt.Sprintf("migration %s verification failed", id))
			}
		}

		if err := guard.VerifyHeld(ctx); err != nil {
			return report, err
		}

		elapsed := time.Since(start)
		if err := r.history.RecordApplied(ctx, conn, id, checksum, elapsed); err != nil {
			r.logError(ctx, "migration.record_failed", "failed recording applied migration", id, checksum, elapsed, err)
			return report, err
		}

		report.Applied = append(report.Applied, id)
		r.logInfo(ctx, "migration.completed", "migration applied", id, checksum, elapsed)
	}

	return report, nil
}

func executeDefinition(ctx context.Context, conn *sql.Conn, def Definition) error {
	if def.Up != nil {
		return def.Up(ctx, conn)
	}
	if len(def.Statements) > 0 {
		for i, stmt := range def.Statements {
			trimmed := strings.TrimSpace(stmt)
			if trimmed == "" {
				continue
			}
			if _, err := conn.ExecContext(ctx, trimmed); err != nil {
				return fmt.Errorf("statement %d failed: %w", i+1, err)
			}
		}
		return nil
	}
	trimmed := strings.TrimSpace(def.Source)
	if trimmed == "" {
		return fmt.Errorf("empty migration source")
	}
	_, err := conn.ExecContext(ctx, trimmed)
	return err
}

func (r *Runner) logInfo(ctx context.Context, event, msg string, id Identity, checksum string, d time.Duration) {
	if r.opts.Logger == nil {
		return
	}
	r.opts.Logger.Info(ctx, event, msg,
		logging.String("component", "migrations"),
		logging.String("owner_type", string(id.OwnerType)),
		logging.String("owner_name", id.OwnerName),
		logging.String("migration_name", id.Name),
		logging.String("checksum", checksum),
		logging.DurationUS("duration_us", d),
	)
}

func (r *Runner) logError(ctx context.Context, event, msg string, id Identity, checksum string, d time.Duration, err error) {
	if r.opts.Logger == nil {
		return
	}
	r.opts.Logger.Error(ctx, event, msg,
		logging.String("component", "migrations"),
		logging.String("owner_type", string(id.OwnerType)),
		logging.String("owner_name", id.OwnerName),
		logging.String("migration_name", id.Name),
		logging.String("checksum", checksum),
		logging.DurationUS("duration_us", d),
		logging.Err(err),
	)
}
