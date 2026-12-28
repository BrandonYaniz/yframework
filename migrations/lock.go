package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// DefaultLockName is the MariaDB advisory lock name used to serialize migrations per database.
const DefaultLockName = "yframework:migrations"

// LockGuard represents a MariaDB session-scoped advisory lock pinned to one
// dedicated *sql.Conn for the entire duration of the migration critical section.
type LockGuard struct {
	mu       sync.Mutex
	conn     *sql.Conn
	lockName string
	connID   uint64
	released bool
}

// AcquireLock obtains a dedicated *sql.Conn from db and acquires a MariaDB
// advisory lock with a bounded timeout. The returned LockGuard retains ownership
// of that connection until Release(ctx) is called.
func AcquireLock(ctx context.Context, db *sql.DB, lockName string, timeout time.Duration) (*LockGuard, error) {
	if db == nil {
		return nil, yerrors.New(yerrors.CodeDatabase, "database connection is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(lockName) == "" {
		lockName = DefaultLockName
	}
	if timeout < 0 {
		timeout = 0
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed to acquire dedicated MariaDB connection for migration lock")
	}

	// Capture server-assigned connection ID for ownership verification.
	var connID uint64
	if err := conn.QueryRowContext(ctx, `SELECT CONNECTION_ID()`).Scan(&connID); err != nil {
		_ = conn.Close()
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed to read MariaDB connection ID for migration lock")
	}

	timeoutSecs := int(math.Ceil(timeout.Seconds()))
	if timeout == 0 {
		timeoutSecs = 0
	}

	var result sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, ?)`, lockName, timeoutSecs).Scan(&result); err != nil {
		_ = conn.Close()
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed to execute MariaDB GET_LOCK")
	}
	if !result.Valid {
		_ = conn.Close()
		return nil, yerrors.New(yerrors.CodeDatabase, "MariaDB GET_LOCK returned NULL due to server error or interruption")
	}
	if result.Int64 != 1 {
		_ = conn.Close()
		return nil, yerrors.New(yerrors.CodeLockContention, fmt.Sprintf("migration advisory lock %q is held by another session", lockName), yerrors.WithRetryable(true))
	}

	return &LockGuard{
		conn:     conn,
		lockName: lockName,
		connID:   connID,
	}, nil
}

// Conn returns the dedicated *sql.Conn holding this advisory lock.
func (g *LockGuard) Conn() *sql.Conn {
	return g.conn
}

// ConnectionID returns the MariaDB CONNECTION_ID() of the owning session.
func (g *LockGuard) ConnectionID() uint64 {
	return g.connID
}

// VerifyHeld confirms on the owning connection that this session still holds the lock.
func (g *LockGuard) VerifyHeld(ctx context.Context) error {
	g.mu.Lock()
	if g.released || g.conn == nil {
		g.mu.Unlock()
		return yerrors.New(yerrors.CodeLockContention, "migration advisory lock is already released")
	}
	conn := g.conn
	lockName := g.lockName
	expectedID := g.connID
	g.mu.Unlock()

	var holder sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT IS_USED_LOCK(?)`, lockName).Scan(&holder); err != nil {
		return yerrors.Wrap(err, yerrors.CodeLockContention, "migration lock ownership verification failed")
	}
	if !holder.Valid || uint64(holder.Int64) != expectedID {
		return yerrors.New(yerrors.CodeLockContention, "migration advisory lock ownership was lost")
	}
	return nil
}

// Release releases the advisory lock on the exact owning connection and closes that connection.
func (g *LockGuard) Release(ctx context.Context) error {
	g.mu.Lock()
	if g.released {
		g.mu.Unlock()
		return nil
	}
	g.released = true
	conn := g.conn
	lockName := g.lockName
	g.conn = nil
	g.mu.Unlock()

	if conn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var result sql.NullInt64
	relErr := conn.QueryRowContext(ctx, `SELECT RELEASE_LOCK(?)`, lockName).Scan(&result)
	closeErr := conn.Close()

	if relErr != nil {
		return yerrors.Wrap(relErr, yerrors.CodeDatabase, "failed to release MariaDB migration advisory lock")
	}
	if !result.Valid || result.Int64 != 1 {
		return yerrors.New(yerrors.CodeLockContention, "MariaDB migration advisory lock was not held by this session at release time")
	}
	if closeErr != nil {
		return yerrors.Wrap(closeErr, yerrors.CodeDatabase, "failed to close dedicated migration lock connection")
	}
	return nil
}
