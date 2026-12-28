package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/mariadb"
)

// StatusState describes the observed state of a registered migration.
type StatusState string

const (
	StatusPending  StatusState = "pending"
	StatusApplied  StatusState = "applied"
	StatusDrift    StatusState = "checksum_drift"
	StatusOrphaned StatusState = "orphaned_in_db"
)

// StatusEntry describes a single migration's validation/application state.
type StatusEntry struct {
	Identity           Identity
	State              StatusState
	RegisteredChecksum string
	AppliedChecksum    string
	AppliedAt          *time.Time
}

// ValidationReport is returned by non-mutating CLIService.Validate.
type ValidationReport struct {
	ServerInfo    mariadb.ServerInfo
	HistoryExists bool
	Entries       []StatusEntry
	PendingCount  int
	DriftCount    int
}

// CLIService provides reusable, application-consumable migration lifecycle
// primitives for `install`, `migrate`, `status`, and strictly non-mutating `validate`.
type CLIService struct {
	db             *sql.DB
	registry       *Registry
	componentOrder []string
	opts           RunnerOptions
	history        *HistoryStore
}

// NewCLIService constructs a CLIService bound to a startup MariaDB connection,
// frozen/registered migration definitions, and resolved component dependency order.
func NewCLIService(db *sql.DB, registry *Registry, componentOrder []string, opts RunnerOptions) *CLIService {
	if opts.MinVersion.Major == 0 {
		opts.MinVersion = mariadb.MinSupportedVersion
	}
	cpOrder := make([]string, len(componentOrder))
	copy(cpOrder, componentOrder)
	return &CLIService{
		db:             db,
		registry:       registry,
		componentOrder: cpOrder,
		opts:           opts,
		history:        NewHistoryStore(),
	}
}

// Migrate applies all pending migrations through the Runner engine.
func (s *CLIService) Migrate(ctx context.Context) (RunReport, error) {
	runner := NewRunner(s.db, s.registry, s.opts)
	return runner.Run(ctx, s.componentOrder)
}

// Status reports applied, pending, checksum-drifted, and orphaned migrations
// without mutating the database (does not create framework_migrations if absent).
func (s *CLIService) Status(ctx context.Context) ([]StatusEntry, error) {
	report, err := s.inspect(ctx)
	if err != nil {
		return nil, err
	}
	return report.Entries, nil
}

// Validate performs strictly non-mutating verification of MariaDB compatibility,
// migration ordering, and checksum integrity. It returns an error if compatibility
// fails or any applied migration has checksum drift.
func (s *CLIService) Validate(ctx context.Context) (ValidationReport, error) {
	report, err := s.inspect(ctx)
	if err != nil {
		return report, err
	}
	if report.DriftCount > 0 {
		return report, yerrors.New(yerrors.CodeMigration, fmt.Sprintf("migration validation failed: %d applied migration(s) have checksum drift", report.DriftCount))
	}
	return report, nil
}

func (s *CLIService) inspect(ctx context.Context) (ValidationReport, error) {
	if s.db == nil {
		return ValidationReport{}, yerrors.New(yerrors.CodeDatabase, "database connection is nil")
	}
	if s.registry == nil {
		return ValidationReport{}, yerrors.New(yerrors.CodeMigration, "migration registry is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ordered, err := s.registry.Ordered(s.componentOrder)
	if err != nil {
		return ValidationReport{}, err
	}

	serverInfo, err := mariadb.VerifyCompatibility(ctx, s.db, s.opts.MinVersion)
	if err != nil {
		return ValidationReport{}, err
	}

	exists, err := s.history.TableExists(ctx, s.db)
	if err != nil {
		return ValidationReport{}, err
	}

	appliedByID := make(map[Identity]AppliedRecord)
	if exists {
		appliedRows, err := s.history.ListApplied(ctx, s.db)
		if err != nil {
			return ValidationReport{}, err
		}
		for _, rec := range appliedRows {
			appliedByID[rec.Identity()] = rec
		}
	}

	report := ValidationReport{
		ServerInfo:    serverInfo,
		HistoryExists: exists,
		Entries:       make([]StatusEntry, 0, len(ordered)),
	}

	seen := make(map[Identity]bool, len(ordered))
	for _, def := range ordered {
		id := def.Identity()
		seen[id] = true
		regSum := def.Checksum()
		if rec, ok := appliedByID[id]; ok {
			at := rec.AppliedAt
			state := StatusApplied
			if rec.Checksum != regSum {
				state = StatusDrift
				report.DriftCount++
			}
			report.Entries = append(report.Entries, StatusEntry{
				Identity:           id,
				State:              state,
				RegisteredChecksum: regSum,
				AppliedChecksum:    rec.Checksum,
				AppliedAt:          &at,
			})
		} else {
			report.PendingCount++
			report.Entries = append(report.Entries, StatusEntry{
				Identity:           id,
				State:              StatusPending,
				RegisteredChecksum: regSum,
			})
		}
	}

	for id, rec := range appliedByID {
		if !seen[id] {
			at := rec.AppliedAt
			report.Entries = append(report.Entries, StatusEntry{
				Identity:        id,
				State:           StatusOrphaned,
				AppliedChecksum: rec.Checksum,
				AppliedAt:       &at,
			})
		}
	}

	return report, nil
}
