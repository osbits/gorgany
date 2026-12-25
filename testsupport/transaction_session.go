package testsupport

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
)

// transactionSession is the session of a test under IsolateByRollback. What goes through it is in
// the test's transaction, and gone with it.
type transactionSession struct {
	dbCore.ISession
	tx     dbCore.IDBTransaction
	driver string

	savepoints atomic.Int64
}

func (s *transactionSession) Executor() dbCore.IQueryExecutor { return s.tx }

func (s *transactionSession) Query() dbCore.IQueryBuilder { return s.tx.Query() }

// Close does nothing: the harness ends the transaction with the test.
func (s *transactionSession) Close() error { return nil }

// Transaction runs fn in a savepoint. When fn fails or panics, what it did is taken back, and the
// test's transaction goes on: on Postgres, a statement that failed would have ended it. On SQL
// Server such a statement ends it all the same, since the driver's sessions have XACT_ABORT on.
func (s *transactionSession) Transaction(
	ctx context.Context, fn func(dbCore.IDBTransaction) error) (err error) {

	set, back := "SAVEPOINT ", "ROLLBACK TO SAVEPOINT "
	if s.driver == DriverSQLServer {
		set, back = "SAVE TRANSACTION ", "ROLLBACK TRANSACTION "
	}
	name := fmt.Sprintf("grg_test_%d", s.savepoints.Add(1))
	if result := s.tx.ExecRaw(ctx, set+name); result.Error != nil {
		return fmt.Errorf("testsupport: beginning a transaction in the test's: %w", result.Error)
	}

	kept := false
	defer func() { // runs on a panic, and on the Goexit of t.FailNow, too
		if kept {
			return
		}
		// The context of a transaction may be why it failed, and this has to happen all the same.
		if result := s.tx.ExecRaw(context.WithoutCancel(ctx), back+name); result.Error != nil {
			err = errors.Join(err, fmt.Errorf(
				"testsupport: rolling back a transaction in the test's: %w", result.Error))
		}
	}()
	if err := fn(s.tx); err != nil {
		return err
	}
	// Begin with a context that is over by now would not commit either.
	if err := ctx.Err(); err != nil {
		return err
	}
	kept = true
	return nil
}
