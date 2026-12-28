package migrations

import (
	"context"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/transaction"
)

// AppliedRecord represents an immutable applied migration row in framework_migrations.
type AppliedRecord struct {
	ID         uint64
	OwnerType  OwnerType
	OwnerName  string
	Name       string
	Checksum   string
	DurationMS uint64
	AppliedAt  time.Time
}

// Identity returns the durable identity tuple of the applied record.
func (r AppliedRecord) Identity() Identity {
	return Identity{
		OwnerType: r.OwnerType,
		OwnerName: r.OwnerName,
		Name:      r.Name,
	}
}

// HistoryStore reads and appends immutable applied records in framework_migrations.
// Forward-only: applied migration rows are never deleted or silently rewritten.
type HistoryStore struct{}

// NewHistoryStore constructs a HistoryStore.
func NewHistoryStore() *HistoryStore {
	return &HistoryStore{}
}

// EnsureSchema creates the framework_migrations table if it does not yet exist.
func (h *HistoryStore) EnsureSchema(ctx context.Context, exec transaction.Executor) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS framework_migrations (
	id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
	owner_type VARCHAR(32) NOT NULL,
	owner_name VARCHAR(128) NOT NULL,
	migration_name VARCHAR(191) NOT NULL,
	checksum CHAR(64) NOT NULL,
	duration_ms BIGINT UNSIGNED NOT NULL DEFAULT 0,
	applied_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
	UNIQUE KEY uq_framework_migrations_identity (owner_type, owner_name, migration_name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`

	if _, err := exec.ExecContext(ctx, ddl); err != nil {
		return yerrors.Wrap(err, yerrors.CodeMigration, "failed to ensure framework_migrations schema")
	}
	return nil
}

// TableExists checks without mutating schema whether framework_migrations exists.
func (h *HistoryStore) TableExists(ctx context.Context, exec transaction.Executor) (bool, error) {
	const q = `SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'framework_migrations'`
	var count int
	if err := exec.QueryRowContext(ctx, q).Scan(&count); err != nil {
		return false, yerrors.Wrap(err, yerrors.CodeDatabase, "failed to check framework_migrations existence")
	}
	return count > 0, nil
}

// ListApplied returns all applied migrations ordered by application ID.
func (h *HistoryStore) ListApplied(ctx context.Context, exec transaction.Executor) ([]AppliedRecord, error) {
	const q = `
SELECT id, owner_type, owner_name, migration_name, checksum, duration_ms, applied_at
FROM framework_migrations
ORDER BY id ASC`

	rows, err := exec.QueryContext(ctx, q)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeMigration, "failed to query framework_migrations")
	}
	defer rows.Close()

	var records []AppliedRecord
	for rows.Next() {
		var rec AppliedRecord
		var ownerType string
		if err := rows.Scan(&rec.ID, &ownerType, &rec.OwnerName, &rec.Name, &rec.Checksum, &rec.DurationMS, &rec.AppliedAt); err != nil {
			return nil, yerrors.Wrap(err, yerrors.CodeMigration, "failed to scan framework_migrations row")
		}
		rec.OwnerType = OwnerType(ownerType)
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeMigration, "failed iterating framework_migrations rows")
	}
	return records, nil
}

// RecordApplied inserts a newly succeeded migration into framework_migrations.
func (h *HistoryStore) RecordApplied(ctx context.Context, exec transaction.Executor, id Identity, checksum string, duration time.Duration) error {
	if len(checksum) != 64 {
		return yerrors.New(yerrors.CodeMigration, "migration checksum must be a 64-character hex SHA-256 digest")
	}
	ms := uint64(0)
	if duration > 0 {
		ms = uint64(duration.Milliseconds())
	}
	const q = `
INSERT INTO framework_migrations (owner_type, owner_name, migration_name, checksum, duration_ms)
VALUES (?, ?, ?, ?, ?)`
	if _, err := exec.ExecContext(ctx, q, string(id.OwnerType), id.OwnerName, id.Name, checksum, ms); err != nil {
		return yerrors.Wrap(err, yerrors.CodeMigration, "failed to record applied migration")
	}
	return nil
}
