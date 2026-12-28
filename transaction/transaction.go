// Package transaction provides narrow, context-aware database/sql transaction
// helpers for yFramework repositories and services.
package transaction

import (
	"context"
	"database/sql"
	stderrors "errors"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// Executor is the minimal database/sql query/exec contract implemented by
// *sql.DB, *sql.Conn, and *sql.Tx.
type Executor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type txContextKey struct{}

// WithTx attaches an active *sql.Tx to ctx so called services/repositories can
// participate in the same transaction without passing *sql.Tx through every domain signature.
func WithTx(ctx context.Context, tx *sql.Tx) context.Context {
	if tx == nil {
		return ctx
	}
	return context.WithValue(ctx, txContextKey{}, tx)
}

// FromContext retrieves an active *sql.Tx from ctx if one is present.
func FromContext(ctx context.Context) (*sql.Tx, bool) {
	if ctx == nil {
		return nil, false
	}
	tx, ok := ctx.Value(txContextKey{}).(*sql.Tx)
	return tx, ok && tx != nil
}

// ExecutorFor returns the active *sql.Tx from ctx if present, otherwise fallback.
func ExecutorFor(ctx context.Context, fallback Executor) Executor {
	if tx, ok := FromContext(ctx); ok {
		return tx
	}
	return fallback
}

// Run executes fn inside a MariaDB transaction. If ctx already carries an active
// transaction (via WithTx), fn joins that existing transaction rather than opening
// an unsupported nested transaction.
//
// On error or panic, newly opened transactions are rolled back before returning
// (or re-panicking). Original error causes are always preserved.
func Run(ctx context.Context, db *sql.DB, opts *sql.TxOptions, fn func(ctx context.Context, tx *sql.Tx) error) error {
	if fn == nil {
		return yerrors.New(yerrors.CodeInvalidInput, "transaction callback is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return yerrors.Wrap(err, yerrors.CodeTimeout, "context canceled before starting transaction")
	}

	// Join existing transaction in context if already inside one.
	if existing, ok := FromContext(ctx); ok {
		return fn(ctx, existing)
	}

	if db == nil {
		return yerrors.New(yerrors.CodeDatabase, "database connection is nil")
	}

	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		if stderrors.Is(err, context.Canceled) || stderrors.Is(err, context.DeadlineExceeded) {
			return yerrors.Wrap(err, yerrors.CodeTimeout, "failed to begin transaction due to context cancellation")
		}
		return yerrors.Wrap(err, yerrors.CodeDatabase, "failed to begin database transaction")
	}

	txCtx := WithTx(ctx, tx)
	committed := false
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := fn(txCtx, tx); err != nil {
		rbErr := tx.Rollback()
		if rbErr != nil && !stderrors.Is(rbErr, sql.ErrTxDone) {
			return stderrors.Join(err, yerrors.Wrap(rbErr, yerrors.CodeDatabase, "failed to rollback transaction"))
		}
		return err
	}

	if err := tx.Commit(); err != nil {
		if stderrors.Is(err, context.Canceled) || stderrors.Is(err, context.DeadlineExceeded) {
			return yerrors.Wrap(err, yerrors.CodeTimeout, "transaction commit interrupted by context cancellation")
		}
		return yerrors.Wrap(err, yerrors.CodeDatabase, "failed to commit database transaction")
	}
	committed = true
	return nil
}
