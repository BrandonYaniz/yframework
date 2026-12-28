package transaction_test

import (
	"context"
	"database/sql"
	stderrors "errors"
	"testing"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/testdb"
	"github.com/BrandonYaniz/yframework/transaction"
)

func TestRunGuardsNilDBAndNilFnWithoutPanic(t *testing.T) {
	err := transaction.Run(context.Background(), nil, nil, func(ctx context.Context, tx *sql.Tx) error {
		return nil
	})
	if !yerrors.IsCode(err, yerrors.CodeDatabase) {
		t.Fatalf("expected CodeDatabase for nil db, got %v", err)
	}

	err = transaction.Run(context.Background(), nil, nil, nil)
	if !yerrors.IsCode(err, yerrors.CodeInvalidInput) {
		t.Fatalf("expected CodeInvalidInput for nil fn, got %v", err)
	}
}

func TestRunRealMariaDBCommitRollbackPanicAndCancellation(t *testing.T) {
	_, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	_, err := db.ExecContext(ctx, `
		CREATE TABLE tx_probe (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			label VARCHAR(64) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4
	`)
	if err != nil {
		t.Fatalf("create probe table: %v", err)
	}

	// 1. Commit persists state, including joined nested call via context.
	err = transaction.Run(ctx, db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(txCtx, `INSERT INTO tx_probe (label) VALUES (?)`, "outer"); err != nil {
			return err
		}
		return transaction.Run(txCtx, db, nil, func(innerCtx context.Context, innerTx *sql.Tx) error {
			if innerTx != tx {
				t.Fatalf("expected nested Run to join existing transaction")
			}
			exec := transaction.ExecutorFor(innerCtx, db)
			_, err := exec.ExecContext(innerCtx, `INSERT INTO tx_probe (label) VALUES (?)`, "inner")
			return err
		})
	})
	if err != nil {
		t.Fatalf("commit transaction failed: %v", err)
	}

	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tx_probe`).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != 2 {
		t.Fatalf("got %d committed rows, want 2", count)
	}

	// 2. Returned error rolls back inserted row and preserves original cause.
	sentinel := yerrors.New(yerrors.CodeConflict, "business rule rejected")
	err = transaction.Run(ctx, db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(txCtx, `INSERT INTO tx_probe (label) VALUES (?)`, "should_rollback"); err != nil {
			return err
		}
		return sentinel
	})
	if !stderrors.Is(err, sentinel) {
		t.Fatalf("expected original sentinel error preserved, got %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tx_probe WHERE label = 'should_rollback'`).Scan(&count); err != nil {
		t.Fatalf("count rollback rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("rolled-back row persisted in database")
	}

	// 3. Panic inside fn rolls back and re-panics.
	didPanic := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				didPanic = true
			}
		}()
		_ = transaction.Run(ctx, db, nil, func(txCtx context.Context, tx *sql.Tx) error {
			_, _ = tx.ExecContext(txCtx, `INSERT INTO tx_probe (label) VALUES (?)`, "panic_row")
			panic("boom")
		})
	}()
	if !didPanic {
		t.Fatalf("expected panic to propagate")
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tx_probe WHERE label = 'panic_row'`).Scan(&count); err != nil {
		t.Fatalf("count panic rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("panic row was not rolled back")
	}

	// 4. Pre-canceled context prevents transaction start.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	err = transaction.Run(canceledCtx, db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		t.Fatalf("fn should not run when context is already canceled")
		return nil
	})
	if !yerrors.IsCode(err, yerrors.CodeTimeout) {
		t.Fatalf("expected CodeTimeout on canceled ctx, got %v", err)
	}
}
